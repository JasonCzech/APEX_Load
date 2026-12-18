package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

var errPrimaryControllerUnavailable = errors.New("primary controller unavailable")

type testQuotaReservationPersistence interface {
	ResizeTestQuotaReservationIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, newReservedVUsers int, newWindowEndAt *time.Time) (bool, *storage.TestQuotaReservation, error)
	ReleaseTestQuotaReservationFloorIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, targetReservedVUsers, floorVUsers int, restoredWindowEndAt *time.Time, updateWindowEnd bool) (bool, *storage.TestQuotaReservation, error)
}

type reserveRunQuotaRequest struct {
	TestID              string     `json:"test_id"`
	NewReservedVUsers   int        `json:"new_reserved_vusers"`
	NewWindowEndAt      *time.Time `json:"new_window_end_at,omitempty"`
	WorkerSlot          int        `json:"worker_slot,omitempty"`
	ExecutionGeneration uint64     `json:"execution_generation,omitempty"`
	RaiseSeq            uint64     `json:"raise_seq,omitempty"`
}

type runQuotaResponse struct {
	Accepted           bool       `json:"accepted"`
	ReservationMissing bool       `json:"reservation_missing,omitempty"`
	ErrorCode          string     `json:"error_code,omitempty"`
	ErrorMessage       string     `json:"error_message,omitempty"`
	ReservedVUsers     int        `json:"reserved_vusers,omitempty"`
	WindowEndAt        *time.Time `json:"window_end_at,omitempty"`
	RaiseSeq           uint64     `json:"raise_seq,omitempty"`
	UpdatedAtUnixNano  int64      `json:"updated_at_unix_nano,omitempty"`
}

type releaseRunQuotaRequest struct {
	TestID                 string     `json:"test_id"`
	TargetReservedVUsers   int        `json:"target_reserved_vusers"`
	FloorVUsers            int        `json:"floor_vusers"`
	RestoredWindowEndAt    *time.Time `json:"restored_window_end_at,omitempty"`
	UpdateWindowEnd        bool       `json:"update_window_end"`
	WorkerSlot             int        `json:"worker_slot,omitempty"`
	ExecutionGeneration    uint64     `json:"execution_generation,omitempty"`
	RaiseSeq               uint64     `json:"raise_seq,omitempty"`
	KnownUpdatedAtUnixNano int64      `json:"known_updated_at_unix_nano,omitempty"`
}

type workerFencedQuotaResizePersistence interface {
	ResizeTestQuotaReservationForWorkerTermIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, workerSlot int, workerGeneration uint64, newReservedVUsers int, newWindowEndAt *time.Time) (bool, *storage.TestQuotaReservation, error)
}

type workerFencedQuotaReleasePersistence interface {
	ReleaseTestQuotaReservationFloorForWorkerTermIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, workerSlot int, workerGeneration uint64, targetReservedVUsers, floorVUsers int, restoredWindowEndAt *time.Time, updateWindowEnd bool) (bool, *storage.TestQuotaReservation, error)
}

type promotionWakeRequest struct {
	TestID        string `json:"test_id,omitempty"`
	GrantID       string `json:"grant_id,omitempty"`
	ExecutionSlot int    `json:"execution_slot,omitempty"`
	Reason        string `json:"reason,omitempty"`
	WaitKind      string `json:"wait_kind,omitempty"`
	TerminalError string `json:"terminal_error,omitempty"`
	PendingReason string `json:"pending_reason,omitempty"`
}

func inferPostShakeoutWaitKind(req promotionWakeRequest) string {
	switch strings.ToLower(strings.TrimSpace(req.WaitKind)) {
	case "pod", "generator", "retry":
		return strings.ToLower(strings.TrimSpace(req.WaitKind))
	}
	lower := strings.ToLower(strings.TrimSpace(req.PendingReason))
	if strings.Contains(lower, "no usable generator") || strings.Contains(lower, "no reachable generator") || strings.Contains(lower, "no generator") {
		return "generator"
	}
	return "pod"
}

func isStalePromotionWakeLocked(cur *ManagedTest, wakeGrantID string, wakeSlot int) bool {
	if cur == nil {
		return false
	}
	if wakeGrantID != "" {
		if lastGrant := strings.TrimSpace(cur.lastGrantID); lastGrant != "" && lastGrant != wakeGrantID {
			return true
		}
		if curGrant := strings.TrimSpace(cur.grantID); curGrant != "" && curGrant != wakeGrantID {
			return true
		}
	}
	if wakeSlot >= 1 {
		switch managedTestEffectivePlacementState(cur) {
		case "in_window":
			if cur.executionSlot >= 1 && cur.executionSlot != wakeSlot {
				return true
			}
		case "granted":
			if cur.grantSlot >= 1 && cur.grantSlot != wakeSlot {
				return true
			}
		}
	}
	return false
}

type stopTestPeerCommandRequest struct {
	TestID string            `json:"test_id"`
	Mode   string            `json:"mode,omitempty"`
	Reason string            `json:"reason,omitempty"`
	Actor  testCreationActor `json:"actor,omitempty"`
}

type clockObservationPeerCommandRequest struct {
	TestID      string           `json:"test_id"`
	Observation ClockObservation `json:"observation"`
}

func (s *Server) handleInternalReserveRunQuota(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.runner == nil || !s.runner.isPrimaryExecutionLeader() {
		writeNotExecutionLeader(w, "", errNotExecutionLeader)
		return
	}
	var req reserveRunQuotaRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	req.TestID = strings.TrimSpace(req.TestID)
	if req.TestID == "" || req.NewReservedVUsers < 0 {
		writeError(w, http.StatusBadRequest, "test_id and non-negative new_reserved_vusers are required")
		return
	}
	if peer, verified := verifiedPeerFromContext(r.Context()); verified {
		// Defense in depth: routing already refuses a worker-scoped command
		// from a sender without a worker slot (internalCmdScopeWorkerLeader in
		// owner_routing.go); the handler does not rely on that.
		if !peer.HasSenderSlot || req.WorkerSlot != peer.SenderSlot || (peer.SenderGeneration > 0 && req.ExecutionGeneration != peer.SenderGeneration) {
			writeError(w, http.StatusForbidden, "worker quota reservation identity does not match authenticated peer slot term")
			return
		}
	}
	unlockScaleQuota := s.runner.lockTestScaleQuota(req.TestID)
	defer unlockScaleQuota()
	if err := s.ensureManagedTestHydratedForCommand(req.TestID); err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if (req.NewWindowEndAt != nil && !req.NewWindowEndAt.IsZero()) ||
		s.shouldValidatePrimaryVUserQuotaRaise(req.TestID, req.NewReservedVUsers) {
		if err := s.validatePrimaryWindowExtensionForQuota(req.TestID, req.NewReservedVUsers, req.NewWindowEndAt); err != nil {
			writeJSON(w, http.StatusOK, runQuotaResponse{
				Accepted:     false,
				ErrorCode:    "quota_exceeded",
				ErrorMessage: err.Error(),
			})
			return
		}
	}
	if _, ok := s.store.(workerFencedQuotaResizePersistence); !ok {
		writeError(w, http.StatusServiceUnavailable, "durable quota reservation store unavailable")
		return
	}
	term, termErr := s.runner.captureExecutionLeaseTerm()
	if termErr != nil {
		writeNotExecutionLeader(w, "", termErr)
		return
	}
	var (
		held bool
		res  *storage.TestQuotaReservation
	)
	err := s.runner.trackDurableWrite(func() error {
		if req.WorkerSlot < 1 {
			return fmt.Errorf("%w: worker_slot >= 1 is required", storage.ErrTestQuotaReservationConflict)
		}
		if req.ExecutionGeneration == 0 {
			return fmt.Errorf("%w: execution_generation is required", storage.ErrTestQuotaReservationConflict)
		}
		workerStore, okW := s.store.(workerFencedQuotaResizePersistence)
		if !okW || workerStore == nil {
			return fmt.Errorf("%w: durable store does not support worker-term-fenced quota resize", storage.ErrTestQuotaReservationConflict)
		}
		var writeErr error
		held, res, writeErr = workerStore.ResizeTestQuotaReservationForWorkerTermIfLeaseHeld(
			r.Context(), term.ownerID, term.generation, req.TestID,
			req.WorkerSlot, req.ExecutionGeneration,
			req.NewReservedVUsers, req.NewWindowEndAt,
		)
		return writeErr
	})
	if err != nil {
		if errors.Is(err, storage.ErrTestQuotaReservationConflict) {
			writeJSON(w, http.StatusOK, runQuotaResponse{
				Accepted:     false,
				ErrorCode:    "reservation_conflict",
				ErrorMessage: err.Error(),
			})
			return
		}
		if errors.Is(err, storage.ErrTestQuotaExceeded) {
			writeJSON(w, http.StatusOK, runQuotaResponse{
				Accepted:     false,
				ErrorCode:    "quota_exceeded",
				ErrorMessage: err.Error(),
			})
			return
		}
		if errors.Is(err, storage.ErrTestQuotaReservationNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !held || res == nil {
		writeNotExecutionLeader(w, "", errNotExecutionLeader)
		return
	}
	recordedSeq := s.runner.recordPrimaryQuotaRaiseSeq(req.TestID, req.RaiseSeq)
	s.runner.mu.Lock()
	if cur := s.runner.tests[req.TestID]; cur != nil && !isTerminalTestStatus(cur.Status) {
		cur.reservedVUsers = res.ReservedVUsers
		cur.reservedWindowEndAt = cloneTimePtr(res.WindowEndAt)
	}
	s.runner.mu.Unlock()
	writeJSON(w, http.StatusOK, runQuotaResponse{
		Accepted:          true,
		ReservedVUsers:    res.ReservedVUsers,
		WindowEndAt:       cloneTimePtr(res.WindowEndAt),
		RaiseSeq:          recordedSeq,
		UpdatedAtUnixNano: res.UpdatedAt.UTC().UnixNano(),
	})
}

func (s *Server) handleInternalReleaseRunQuota(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.runner == nil || !s.runner.isPrimaryExecutionLeader() {
		writeNotExecutionLeader(w, "", errNotExecutionLeader)
		return
	}
	var req releaseRunQuotaRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	req.TestID = strings.TrimSpace(req.TestID)
	if req.TestID == "" || req.TargetReservedVUsers < 0 || req.FloorVUsers < 0 {
		writeError(w, http.StatusBadRequest, "test_id and non-negative reservation bounds are required")
		return
	}
	if peer, verified := verifiedPeerFromContext(r.Context()); verified {
		// Defense in depth: routing already refuses a worker-scoped command
		// from a sender without a worker slot (owner_routing.go).
		if !peer.HasSenderSlot || req.WorkerSlot != peer.SenderSlot || (peer.SenderGeneration > 0 && req.ExecutionGeneration != peer.SenderGeneration) {
			writeError(w, http.StatusForbidden, "worker quota release identity does not match authenticated peer slot term")
			return
		}
	}
	unlockScaleQuota := s.runner.lockTestScaleQuota(req.TestID)
	defer unlockScaleQuota()
	var (
		conflictExisting *storage.TestQuotaReservation
		priorReserved    = -1
		held             bool
		res              *storage.TestQuotaReservation
	)
	if reader, okR := s.store.(interface {
		GetTestQuotaReservation(ctx context.Context, testID string) (*storage.TestQuotaReservation, error)
	}); okR && reader != nil {
		if existing, getErr := reader.GetTestQuotaReservation(r.Context(), req.TestID); getErr == nil && existing != nil {
			conflictExisting = existing
			priorReserved = existing.ReservedVUsers
		}
	}
	curSeq := s.runner.primaryQuotaRaiseSeqFor(req.TestID)
	conflictResp := func(msg string) runQuotaResponse {
		resp := runQuotaResponse{
			Accepted:     false,
			ErrorCode:    "reservation_conflict",
			ErrorMessage: msg,
		}
		if conflictExisting != nil {
			resp.ReservedVUsers = conflictExisting.ReservedVUsers
			resp.WindowEndAt = cloneTimePtr(conflictExisting.WindowEndAt)
			if !conflictExisting.UpdatedAt.IsZero() {
				resp.UpdatedAtUnixNano = conflictExisting.UpdatedAt.UTC().UnixNano()
			}
		}
		return resp
	}
	if curSeq > 0 && req.RaiseSeq < curSeq {
		writeJSON(w, http.StatusOK, conflictResp("stale quota release superseded by newer quota reservation"))
		return
	}
	if _, ok := s.store.(workerFencedQuotaReleasePersistence); !ok {
		writeError(w, http.StatusServiceUnavailable, "durable quota reservation store unavailable")
		return
	}
	term, termErr := s.runner.captureExecutionLeaseTerm()
	if termErr != nil {
		writeNotExecutionLeader(w, "", termErr)
		return
	}
	if curSeq == 0 && req.KnownUpdatedAtUnixNano > 0 && conflictExisting != nil &&
		!conflictExisting.UpdatedAt.IsZero() && conflictExisting.UpdatedAt.UTC().UnixNano() > req.KnownUpdatedAtUnixNano {
		writeJSON(w, http.StatusOK, conflictResp("stale quota release superseded by newer durable quota reservation update"))
		return
	}
	err := s.runner.trackDurableWrite(func() error {
		if req.WorkerSlot < 1 {
			return fmt.Errorf("%w: worker_slot >= 1 is required", storage.ErrTestQuotaReservationConflict)
		}
		if req.ExecutionGeneration == 0 {
			return fmt.Errorf("%w: execution_generation is required", storage.ErrTestQuotaReservationConflict)
		}
		workerStore, okW := s.store.(workerFencedQuotaReleasePersistence)
		if !okW || workerStore == nil {
			return fmt.Errorf("%w: durable store does not support worker-term-fenced quota release", storage.ErrTestQuotaReservationConflict)
		}
		var writeErr error
		held, res, writeErr = workerStore.ReleaseTestQuotaReservationFloorForWorkerTermIfLeaseHeld(
			r.Context(), term.ownerID, term.generation, req.TestID,
			req.WorkerSlot, req.ExecutionGeneration,
			req.TargetReservedVUsers, req.FloorVUsers, req.RestoredWindowEndAt, req.UpdateWindowEnd,
		)
		return writeErr
	})
	if err != nil {
		if errors.Is(err, storage.ErrTestQuotaReservationNotFound) {
			writeJSON(w, http.StatusOK, runQuotaResponse{Accepted: true, ReservationMissing: true})
			return
		}
		if errors.Is(err, storage.ErrTestQuotaReservationConflict) {
			writeJSON(w, http.StatusOK, runQuotaResponse{
				Accepted:     false,
				ErrorCode:    "reservation_conflict",
				ErrorMessage: err.Error(),
			})
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !held || res == nil {
		writeNotExecutionLeader(w, "", errNotExecutionLeader)
		return
	}
	s.runner.mu.Lock()
	if cur := s.runner.tests[req.TestID]; cur != nil {
		if priorReserved < 0 || cur.reservedVUsers > priorReserved {
			priorReserved = cur.reservedVUsers
		}
		if !isTerminalTestStatus(cur.Status) {
			cur.reservedVUsers = res.ReservedVUsers
			if req.UpdateWindowEnd {
				cur.reservedWindowEndAt = cloneTimePtr(res.WindowEndAt)
			}
		}
	}
	s.runner.mu.Unlock()
	if priorReserved >= 0 && res.ReservedVUsers < priorReserved {
		s.launchBackground(func() {
			s.runner.promotePendingTests()
		})
	}
	writeJSON(w, http.StatusOK, runQuotaResponse{
		Accepted:          true,
		ReservedVUsers:    res.ReservedVUsers,
		WindowEndAt:       cloneTimePtr(res.WindowEndAt),
		UpdatedAtUnixNano: res.UpdatedAt.UTC().UnixNano(),
	})
}

func (s *Server) handleInternalPromotionWake(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.runner == nil {
		writeNotExecutionLeader(w, "", errNotExecutionLeader)
		return
	}
	var req promotionWakeRequest
	if r.Body != nil && r.ContentLength != 0 {
		if !decodeJSONBody(w, r, &req) {
			return
		}
	}
	wakeTestID := strings.TrimSpace(req.TestID)
	wakeGrantID := strings.TrimSpace(req.GrantID)
	wakeReason := strings.TrimSpace(req.Reason)
	if wakeTestID != "" {
		s.runner.refreshTestProjectionFromStore(wakeTestID)
	}
	allowPostShakeoutPending := wakeTestID == "" && strings.TrimSpace(req.TerminalError) == ""
	if wakeTestID != "" && wakeReason == "post_shakeout_pending" && strings.TrimSpace(req.TerminalError) == "" {
		s.runner.mu.RLock()
		resolved := s.runner.resolveRefKeyLocked(wakeTestID)
		if cur := s.runner.tests[resolved]; cur != nil && strings.EqualFold(strings.TrimSpace(cur.Status), "PENDING") {
			ps := managedTestEffectivePlacementState(cur)
			allowPostShakeoutPending = !isStalePromotionWakeLocked(cur, wakeGrantID, req.ExecutionSlot) && (ps == "" || ps == "unbound" || ps == "bound_idle")
		}
		s.runner.mu.RUnlock()
	}
	postShakeoutWaitKind := ""
	if wakeReason == "post_shakeout_pending" {
		postShakeoutWaitKind = inferPostShakeoutWaitKind(req)
	}
	switch wakeReason {
	case "worker_slot_admitted", "test_terminal", "generators_recovered":
		// Only positive capacity/admission signals clear the slot's generator
		// wait backoff; worker-side refusals, deferrals, and poll/requeue
		// wakes preserve it so anti-spin protection stays intact.
		if req.ExecutionSlot > 0 {
			s.runner.clearSlotGeneratorWaitBackoff(req.ExecutionSlot)
		} else {
			s.runner.clearSlotGeneratorWaitBackoff(-1)
		}
	case "post_shakeout_pending":
		if allowPostShakeoutPending && req.ExecutionSlot > 0 {
			switch postShakeoutWaitKind {
			case "generator":
				s.runner.setSlotGeneratorWaitBackoff(req.ExecutionSlot)
			case "pod":
				s.runner.setSlotPodCapacityWaitBackoff(req.ExecutionSlot)
			}
		}
	default:
	}
	s.runner.haTestRefresh.expire()
	s.wakeTestMirror()
	if s.runner.isPrimaryExecutionLeader() {
		s.launchBackground(func() {
			var skippedStale atomic.Bool
			processWake := func() error {
				skippedStale.Store(false)
				if wakeTestID == "" {
					return nil
				}
				term, termErr := s.runner.captureExecutionLeaseTerm()
				if termErr != nil {
					if !errors.Is(termErr, errNotExecutionLeader) && !errors.Is(termErr, storage.ErrSchedulerLeaseLocalDeadline) {
						return errors.Join(errStartAdmissionEvidenceStale, termErr)
					}
					if s.runner.isPrimaryExecutionLeader() {
						return errors.Join(errStartAdmissionEvidenceStale, termErr)
					}
					return nil
				}
				var (
					ciIdentity        queuedStartRecoveryIdentity
					ciIdentityOK      bool
					isPendingStatus   bool
					isPreGrantPending bool
					staleGrantWake    bool
				)
				s.runner.mu.RLock()
				resolvedWakeID := s.runner.resolveRefKeyLocked(wakeTestID)
				if cur := s.runner.tests[resolvedWakeID]; cur != nil {
					staleGrantWake = isStalePromotionWakeLocked(cur, wakeGrantID, req.ExecutionSlot)
					isPendingStatus = strings.EqualFold(strings.TrimSpace(cur.Status), "PENDING")
					if isPendingStatus {
						ps := managedTestEffectivePlacementState(cur)
						isPreGrantPending = !staleGrantWake && (ps == "" || ps == "unbound" || ps == "bound_idle")
					}
					if s.runner.queuedCIStartupRecoveryEligibleLocked(cur) {
						if _, ciErr := decodeCIRunMetadata(cur.MaterializationKey); ciErr == nil {
							ciIdentity, ciIdentityOK = queuedStartRecoveryIdentityForTest(cur)
						}
					}
				}
				s.runner.mu.RUnlock()
				if staleGrantWake {
					skippedStale.Store(true)
					return nil
				}
				if termMsg := strings.TrimSpace(req.TerminalError); termMsg != "" {
					switch {
					case isPreGrantPending:
						return s.runner.failPendingPromotionGateWithTerm(resolvedWakeID, "pending test promotion gate failed: "+termMsg, term)
					case isPendingStatus:
						// A stale wake from an earlier slot attempt must not fail a PENDING run that moved to a newer slot/grant.
						return nil
					case ciIdentityOK:
						return s.runner.failCIRunBeforeExecutionForIdentityWithTerm(resolvedWakeID, "remote worker refused queued CI start: "+termMsg, true, &term, &ciIdentity)
					default:
						return s.runner.reconcileAsyncScheduledRemoteStartOutcomeErrWithTerm(wakeTestID, errors.New(termMsg), term)
					}
				}
				if wakeReason == "post_shakeout_pending" && !isPreGrantPending {
					return nil
				}
				if isPreGrantPending &&
					wakeReason == "post_shakeout_pending" &&
					strings.TrimSpace(req.PendingReason) != "" {
					effectiveReason := strings.TrimSpace(req.PendingReason)
					intendedSlot := 0
					hasIntended := false
					if postShakeoutWaitKind == "pod" && req.ExecutionSlot >= 1 {
						effectiveReason, intendedSlot = s.runner.workerPodDeferReasonAndIntendedSlot(resolvedWakeID, req.ExecutionSlot, req.PendingReason)
						hasIntended = true
					} else if postShakeoutWaitKind == "generator" {
						effectiveReason = pendingNoUsableGeneratorReason
					} else {
						effectiveReason = formatPendingPromotionDeferralReason(resolvedWakeID, effectiveReason)
					}
					var (
						pendingErr     error
						updatedPending bool
					)
					s.runner.mu.Lock()
					if cur := s.runner.tests[resolvedWakeID]; cur != nil && strings.EqualFold(strings.TrimSpace(cur.Status), "PENDING") {
						ps := managedTestEffectivePlacementState(cur)
						if !isStalePromotionWakeLocked(cur, wakeGrantID, req.ExecutionSlot) && (ps == "" || ps == "unbound" || ps == "bound_idle") {
							updatedPending = true
							pendingErr = s.runner.markTestPendingLockedWithExpectedTerm(cur, effectiveReason, &term)
						}
					}
					s.runner.mu.Unlock()
					if pendingErr != nil {
						return pendingErr
					}
					if updatedPending && hasIntended {
						s.runner.setTestIntendedSlotBestEffort(context.Background(), resolvedWakeID, intendedSlot, term)
					}
				}
				if isPreGrantPending && wakeReason == "post_shakeout_pending" && (postShakeoutWaitKind == "generator" || postShakeoutWaitKind == "retry") {
					s.runner.enqueuePendingPromotionRetryWithTerm(term)
				}
				if ciIdentityOK {
					s.runner.enqueueQueuedCIRecoveryRetryForIdentityWithTerm(resolvedWakeID, ciIdentity, term)
					return nil
				}
				return s.runner.reconcileAsyncScheduledRemoteStartOutcomeErrWithTerm(wakeTestID, nil, term)
			}
			if wakeErr := processWake(); wakeErr != nil &&
				(!errors.Is(wakeErr, errNotExecutionLeader) || errors.Is(wakeErr, errStartAdmissionEvidenceStale)) {
				s.runner.enqueueTermFencedRetry("promotion-wake:"+wakeTestID+":"+wakeReason, "reconcile worker promotion wake", processWake)
			}
			if !skippedStale.Load() {
				s.runner.ReconcilePendingTests()
			}
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"controller_id": s.controllerID,
	})
}

func (s *Server) handleInternalStopTest(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.runner == nil || !s.runner.isExecutionLeader() {
		writeNotExecutionLeader(w, "", errNotExecutionLeader)
		return
	}
	var req stopTestPeerCommandRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	req.TestID = strings.TrimSpace(req.TestID)
	if req.TestID == "" {
		writeError(w, http.StatusBadRequest, "test_id is required")
		return
	}
	if err := s.ensureManagedTestHydratedForCommand(req.TestID); err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "stop"
	}
	peer, _ := verifiedPeerFromContext(r.Context())
	actor := req.Actor
	if strings.TrimSpace(actor.Subject) == "" && strings.TrimSpace(actor.DisplayName) == "" && peer.SourceController != "" {
		actor = systemTestCreationActor("peer:" + peer.SourceController)
	} else {
		actor = normalizeTestCreationActor(actor)
	}
	var err error
	switch mode {
	case "stop":
		err = s.runner.StopTestAsActor(req.TestID, actor)
	case "abort":
		err = s.runner.AbortTestAsActor(req.TestID, actor)
	case "abort_ci":
		err = s.runner.AbortCIRunAsActor(req.TestID, req.Reason, actor)
	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported stop-test mode %q", req.Mode))
		return
	}
	if err != nil {
		if errors.Is(err, errWrongExecutionSlot) || errors.Is(err, errPrimarySlotRequired) {
			w.Header().Set(ownerMismatchHeader, "1")
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": err.Error(),
				"code":  "owner_slot_mismatch",
			})
			return
		}
		writeStopErrorForTest(w, s.runner, s.testStatusForRoutingError(req.TestID), err)
		return
	}
	slog.Info("internal peer stop-test executed",
		"test_id", req.TestID,
		"mode", mode,
		"source_controller", peer.SourceController,
		"sender_slot", peer.SenderSlot,
		"sender_generation", peer.SenderGeneration,
		"actor_type", actor.Type,
		"actor_subject", actor.Subject,
	)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"test_id": req.TestID,
		"mode":    mode,
	})
}

func (s *Server) handleInternalRecordClockObservation(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.runner == nil || !s.runner.isExecutionLeader() {
		writeNotExecutionLeader(w, "", errNotExecutionLeader)
		return
	}
	var req clockObservationPeerCommandRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	req.TestID = strings.TrimSpace(req.TestID)
	if req.TestID == "" {
		writeError(w, http.StatusBadRequest, "test_id is required")
		return
	}
	// Only the controller running the test in its window accepts a clock
	// observation for it (SO-15); senders route by the test's slot.
	s.runner.mu.RLock()
	cur := s.runner.tests[s.runner.resolveRefKeyLocked(req.TestID)]
	ownsWindow := cur != nil && !isTerminalTestStatus(cur.Status) &&
		cur.executionSlot == s.runner.runnerExecutionSlot() &&
		managedTestEffectivePlacementState(cur) == "in_window"
	s.runner.mu.RUnlock()
	if !ownsWindow {
		w.Header().Set(ownerMismatchHeader, "1")
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "test is not running in this controller's execution window",
			"code":  "owner_slot_mismatch",
		})
		return
	}
	s.runner.recordClockObservation(req.TestID, req.Observation)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"test_id": req.TestID,
	})
}

func (s *Server) ensureManagedTestHydratedForCommand(idOrRef string) error {
	return s.ensureManagedTestHydratedForCommandWithGrant(idOrRef, "")
}

func (s *Server) ensureManagedTestHydratedForCommandWithGrant(idOrRef, expectedGrantID string) error {
	if s == nil || s.runner == nil || s.store == nil {
		return nil
	}
	id := strings.TrimSpace(idOrRef)
	if id == "" {
		return nil
	}
	trimmedGrantID := strings.TrimSpace(expectedGrantID)
	s.runner.mu.RLock()
	resolved := s.runner.resolveRefKeyLocked(id)
	existing := s.runner.tests[resolved]
	inWindowOnSlot := existing != nil &&
		!isTerminalTestStatus(existing.Status) &&
		!strings.EqualFold(strings.TrimSpace(existing.Status), "PENDING") &&
		!strings.EqualFold(strings.TrimSpace(existing.Status), "QUEUED") &&
		managedTestEffectivePlacementState(existing) == "in_window" &&
		existing.executionSlot == s.runner.runnerExecutionSlot() &&
		(trimmedGrantID == "" || strings.TrimSpace(existing.lastGrantID) == trimmedGrantID)
	s.runner.mu.RUnlock()

	if inWindowOnSlot {
		return nil
	}
	readSeq := s.runner.grantStateSeq.Load()
	record, err := s.store.GetTest(resolved)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if trimmedGrantID != "" {
				return s.runner.evictMissingStoredTest(resolved, readSeq)
			}
			return nil
		}
		return err
	}
	if record == nil {
		if trimmedGrantID != "" {
			return s.runner.evictMissingStoredTest(resolved, readSeq)
		}
		return nil
	}
	s.runner.testReloadMu.Lock()
	defer s.runner.testReloadMu.Unlock()
	_, err = s.runner.applyStoredTestRecordsLocked(
		[]*storage.TestRecord{record},
		storedTestApplyScope{
			limitDeletes:         true,
			readRefresh:          true,
			grantStateReadSeq:    readSeq,
			hasGrantStateReadSeq: true,
		},
		s.runner.holdsExecutionLeadership(),
		s.runner.currentExecutionFenceToken(),
	)
	if err == nil {
		if quotaReader, okQ := s.store.(interface {
			GetTestQuotaReservation(ctx context.Context, testID string) (*storage.TestQuotaReservation, error)
		}); okQ && quotaReader != nil {
			if qRes, qErr := quotaReader.GetTestQuotaReservation(context.Background(), record.ID); qErr == nil && qRes != nil {
				s.runner.mu.Lock()
				if cur := s.runner.tests[record.ID]; cur != nil && !isTerminalTestStatus(cur.Status) {
					cur.reservedVUsers = qRes.ReservedVUsers
					cur.reservedWindowEndAt = cloneTimePtr(qRes.WindowEndAt)
				}
				s.runner.mu.Unlock()
			}
		}
	}
	return err
}

func (s *Server) shouldValidatePrimaryVUserQuotaRaise(testID string, newReservedVUsers int) bool {
	if s == nil || s.runner == nil || strings.TrimSpace(testID) == "" {
		return false
	}
	s.runner.mu.RLock()
	defer s.runner.mu.RUnlock()
	test := s.runner.tests[testID]
	if test == nil {
		return false
	}
	return newReservedVUsers > test.reservedVUsers || newReservedVUsers > test.TotalVUsers
}

func (s *Server) validatePrimaryWindowExtensionForQuota(testID string, newReservedVUsers int, requestedEndAt *time.Time) error {
	if s == nil || s.runner == nil {
		return nil
	}
	now := time.Now().UTC()
	s.runner.mu.RLock()
	test := s.runner.tests[testID]
	if test == nil {
		s.runner.mu.RUnlock()
		return nil
	}
	launchStart := now
	if test.StartedAt != nil && !test.StartedAt.IsZero() && (test.Status == "RUNNING" || test.Status == "PAUSED" || test.Status == "STOPPING") {
		launchStart = test.StartedAt.UTC()
	}
	conflictStart := now
	originalStart := calendarTestStart(test)
	if originalStart.IsZero() {
		originalStart = conflictStart
	}
	if originalStart.After(conflictStart) {
		conflictStart = originalStart.UTC()
	}
	evidenceStart := launchStart
	if conflictStart.Before(evidenceStart) {
		evidenceStart = conflictStart
	}
	full := launchWindowForTestAt(test, originalStart, now)
	openEnded := full.OpenEnded
	targetEndAt := full.EndAt.UTC()
	if !openEnded {
		if requestedEndAt != nil && !requestedEndAt.IsZero() {
			targetEndAt = requestedEndAt.UTC()
		}
		if reservedWin := effectiveReservedQuotaWindowEndLocked(test); reservedWin != nil && !reservedWin.IsZero() && reservedWin.UTC().After(targetEndAt) {
			targetEndAt = reservedWin.UTC()
		}
	}
	if !openEnded && !targetEndAt.After(evidenceStart) {
		s.runner.mu.RUnlock()
		return nil
	}
	timeslotID := ""
	if test.TimeslotID != nil {
		timeslotID = strings.TrimSpace(*test.TimeslotID)
	}
	projectID := test.ProjectID
	poolID := testAssignedPoolID(test)
	s.runner.mu.RUnlock()

	evidenceWindow := LaunchWindow{
		OpenEnded:       openEnded,
		StartAt:         evidenceStart,
		EndAt:           targetEndAt,
		DurationSeconds: int(targetEndAt.Sub(evidenceStart).Seconds()),
	}
	evidence := s.runner.loadLaunchWindowEvidenceWithBoundTimeslotForProject(evidenceWindow, timeslotID, projectID, poolID)

	s.runner.mu.Lock()
	defer s.runner.mu.Unlock()
	test = s.runner.tests[testID]
	if test == nil {
		return nil
	}
	if !openEnded {
		if reservedWinNow := effectiveReservedQuotaWindowEndLocked(test); reservedWinNow != nil && !reservedWinNow.IsZero() && reservedWinNow.UTC().After(targetEndAt) {
			return errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("reserved quota window advanced while launch evidence was loaded; retry"))
		}
	}
	targetVUsers := max(test.TotalVUsers, newReservedVUsers)
	projGroups, _ := projectReservedCapacityGroups(test, targetVUsers)
	proposal := *test
	proposal.Groups = projGroups
	proposal.TotalVUsers = targetVUsers
	if proposal.TimeslotID != nil && strings.TrimSpace(*proposal.TimeslotID) != "" && s.runner.reservationStore != nil {
		tsWindow := LaunchWindow{
			OpenEnded:       openEnded,
			StartAt:         launchStart,
			EndAt:           targetEndAt,
			DurationSeconds: int(targetEndAt.Sub(launchStart).Seconds()),
		}
		if err := s.runner.validateExplicitTimeslotWindowLocked(&proposal, tsWindow, evidence); err != nil {
			return err
		}
	}
	if openEnded || targetEndAt.After(conflictStart) {
		cWindow := LaunchWindow{
			OpenEnded:       openEnded,
			StartAt:         conflictStart,
			EndAt:           targetEndAt,
			DurationSeconds: int(targetEndAt.Sub(conflictStart).Seconds()),
		}
		cProposal := proposal
		cProposal.Groups = append([]TestGroup(nil), projGroups...)
		if !openEnded {
			needed := targetEndAt.Sub(conflictStart)
			if needed > cProposal.Duration {
				cProposal.Duration = needed
				cProposal.DurationStr = needed.String()
			}
			cProposal.CumulativePause = 0
			cProposal.PausedAt = nil
			cProposal.StartDelay = ""
			cProposal.ResourceBaseline = false
			cProposal.StopAt = nil
			for i := range cProposal.Groups {
				if cProposal.Groups[i].RuntimeState == "ended" {
					continue
				}
				cProposal.Groups[i].stageDriven = false
				cProposal.Groups[i].TargetDuration = ""
				cProposal.Groups[i].Stages = nil
				cProposal.Groups[i].StartOffset = ""
			}
		}
		cProposal.TrafficProfile = nil
		cProposal.CapacityAdvisory = s.runner.projectReservedCapacityAdvisoryLocked(test, targetVUsers)
		if conflicts := s.runner.launchWindowConflictsWithEvidenceLocked(&cProposal, cWindow, conflictStart, cProposal.ID, "", evidence); len(conflicts) > 0 {
			return fmt.Errorf("runtime adjustment conflicts with launch window: %s", conflicts[0].Message)
		}
	}
	return nil
}

func (tr *TestRunner) validateExplicitTimeslotWindowLocked(test *ManagedTest, window LaunchWindow, evidence launchWindowEvidence) error {
	if test == nil || test.TimeslotID == nil || tr.reservationStore == nil {
		return nil
	}
	slotID := strings.TrimSpace(*test.TimeslotID)
	if slotID == "" {
		return nil
	}
	if evidence.reservationErr != nil {
		return errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("load bound capacity timeslot %q: %w", slotID, evidence.reservationErr))
	}
	var reservation *storage.CapacityReservation
	for _, candidate := range evidence.boundTimeslots {
		if candidate != nil && strings.TrimSpace(candidate.ID) == slotID {
			reservation = candidate
			break
		}
	}
	if reservation == nil {
		return fmt.Errorf("bound capacity timeslot %q is no longer available", slotID)
	}
	if reservation.ApprovalState != "approved" {
		return fmt.Errorf("bound capacity timeslot %q is no longer approved (state %q)", slotID, reservation.ApprovalState)
	}
	if reservation.BoundTestID == nil || *reservation.BoundTestID != test.ID {
		return fmt.Errorf("bound capacity timeslot %q is no longer bound to this run", slotID)
	}
	if !evidence.covers(window) {
		return errors.Join(errStartAdmissionEvidenceStale, fmt.Errorf("bound capacity timeslot evidence is stale because the run window changed"))
	}
	if err := reservationFitError(reservation, window.StartAt, window.EndAt, test.TotalVUsers); err != nil {
		return fmt.Errorf("bound capacity timeslot %q no longer fits this run: %w", slotID, err)
	}
	return nil
}

type runtimeQuotaAdjustment struct {
	applied                bool
	testID                 string
	previousReserved       int
	previousWindowEnd      *time.Time
	usedPrimaryRPC         bool
	workerSlot             int
	executionGeneration    uint64
	raiseSeq               uint64
	knownUpdatedAtUnixNano int64
}

func mergeRuntimeQuotaAdjustments(adjs ...runtimeQuotaAdjustment) runtimeQuotaAdjustment {
	var merged runtimeQuotaAdjustment
	for _, adj := range adjs {
		if !adj.applied {
			continue
		}
		if !merged.applied {
			merged = runtimeQuotaAdjustment{
				applied:                true,
				testID:                 adj.testID,
				previousReserved:       adj.previousReserved,
				previousWindowEnd:      cloneTimePtr(adj.previousWindowEnd),
				usedPrimaryRPC:         adj.usedPrimaryRPC,
				workerSlot:             adj.workerSlot,
				executionGeneration:    adj.executionGeneration,
				raiseSeq:               adj.raiseSeq,
				knownUpdatedAtUnixNano: adj.knownUpdatedAtUnixNano,
			}
			continue
		}
		if merged.testID == "" {
			merged.testID = adj.testID
		}
		if adj.previousReserved < merged.previousReserved {
			merged.previousReserved = adj.previousReserved
		}
		merged.usedPrimaryRPC = merged.usedPrimaryRPC || adj.usedPrimaryRPC
		if merged.workerSlot == 0 && adj.workerSlot > 0 {
			merged.workerSlot = adj.workerSlot
		}
		if merged.executionGeneration == 0 && adj.executionGeneration > 0 {
			merged.executionGeneration = adj.executionGeneration
		}
		if adj.raiseSeq > merged.raiseSeq {
			merged.raiseSeq = adj.raiseSeq
		}
		if adj.knownUpdatedAtUnixNano > merged.knownUpdatedAtUnixNano {
			merged.knownUpdatedAtUnixNano = adj.knownUpdatedAtUnixNano
		}
	}
	return merged
}

func (tr *TestRunner) newShrinkQuotaAdjustment(testID string, floor int, usedPrimaryRPC bool, execGen uint64) runtimeQuotaAdjustment {
	if tr != nil {
		if execGen == 0 && tr.leadership != nil {
			_, execGen = tr.leadership.executionLeaseTerm()
		}
		if execGen == 0 {
			workerSlot := tr.runnerExecutionSlot()
			tr.mu.RLock()
			if cur := tr.tests[testID]; cur != nil && cur.executionSlot == workerSlot && cur.executionGeneration > 0 {
				execGen = cur.executionGeneration
			}
			tr.mu.RUnlock()
		}
	}
	return tr.newShrinkQuotaAdjustmentLocked(nil, testID, floor, usedPrimaryRPC, execGen)
}

func (tr *TestRunner) newShrinkQuotaAdjustmentLocked(cur *ManagedTest, testID string, floor int, usedPrimaryRPC bool, execGen uint64) runtimeQuotaAdjustment {
	adj := runtimeQuotaAdjustment{
		applied:             true,
		testID:              testID,
		previousReserved:    floor,
		usedPrimaryRPC:      usedPrimaryRPC,
		executionGeneration: execGen,
	}
	if tr != nil {
		adj.workerSlot = tr.runnerExecutionSlot()
		if adj.executionGeneration == 0 && tr.leadership != nil {
			_, adj.executionGeneration = tr.leadership.executionLeaseTerm()
		}
		if adj.executionGeneration == 0 && cur != nil && cur.executionSlot == adj.workerSlot && cur.executionGeneration > 0 {
			adj.executionGeneration = cur.executionGeneration
		}
		adj.knownUpdatedAtUnixNano = tr.quotaKnownUpdatedAtFor(testID)
	}
	return adj
}

func (tr *TestRunner) ensureQuotaShrinkAdjustment(testID string, floor int, shrinkToFloor bool, adjs ...runtimeQuotaAdjustment) runtimeQuotaAdjustment {
	merged := mergeRuntimeQuotaAdjustments(adjs...)
	if shrinkToFloor {
		if !merged.applied {
			return tr.newShrinkQuotaAdjustment(testID, floor, tr != nil && tr.scaleOutEnabled && tr.runnerExecutionSlot() >= 1, 0)
		}
		if merged.previousReserved > floor {
			merged.previousReserved = floor
		}
	}
	return merged
}

func hasBoundCapacityTimeslot(test *ManagedTest) bool {
	return test != nil && test.TimeslotID != nil && strings.TrimSpace(*test.TimeslotID) != ""
}

func shouldAdvanceCommittedCapacityWindowLocked(test *ManagedTest, targetWindowEnd *time.Time, quotaReserved bool) bool {
	if test == nil || hasBoundCapacityTimeslot(test) || targetWindowEnd == nil || targetWindowEnd.IsZero() {
		return false
	}
	if test.CapacityWindowEndAt != nil && !test.CapacityWindowEndAt.IsZero() {
		return targetWindowEnd.After(*test.CapacityWindowEndAt)
	}
	return quotaReserved
}

func effectiveReservedQuotaWindowEndLocked(test *ManagedTest) *time.Time {
	if test == nil {
		return nil
	}
	if test.reservedWindowEndAt != nil && !test.reservedWindowEndAt.IsZero() {
		return test.reservedWindowEndAt
	}
	if hasBoundCapacityTimeslot(test) {
		return nil
	}
	return test.CapacityWindowEndAt
}

func workerWithinReservedQuotaWindowLocked(test, proposal *ManagedTest, now time.Time) bool {
	if test == nil || proposal == nil {
		return false
	}
	proposedCeiling := admissionVUserCeiling(proposal)
	if proposedCeiling > test.reservedVUsers {
		return false
	}
	start := calendarTestStart(proposal)
	if start.IsZero() {
		start = now.UTC()
	}
	proposedWindow := launchWindowForTestAt(proposal, start, now.UTC())
	if reservedWin := effectiveReservedQuotaWindowEndLocked(test); reservedWin != nil && !reservedWin.IsZero() {
		return !proposedWindow.OpenEnded && !proposedWindow.EndAt.After(*reservedWin)
	}
	if proposedWindow.OpenEnded && launchWindowForTestAt(test, start, now.UTC()).OpenEnded {
		return true
	}
	return proposal.Duration <= test.Duration && proposal.CumulativePause <= test.CumulativePause
}

func runtimeProposalWindowEnd(proposal *ManagedTest, now time.Time) *time.Time {
	if proposal == nil {
		return nil
	}
	start := calendarTestStart(proposal)
	if start.IsZero() {
		start = now.UTC()
	}
	proposedWindow := launchWindowForTestAt(proposal, start, now.UTC())
	if proposedWindow.OpenEnded || proposedWindow.EndAt.IsZero() {
		return nil
	}
	endUTC := proposedWindow.EndAt.UTC()
	return &endUTC
}

func (tr *TestRunner) workerBypassesMirrorQuotaLocked(test, proposal *ManagedTest, now time.Time) bool {
	if tr == nil || !tr.scaleOutEnabled || tr.runnerExecutionSlot() < 1 {
		return false
	}
	return workerWithinReservedQuotaWindowLocked(test, proposal, now)
}

func (tr *TestRunner) bumpQuotaRaiseSeqAndClearPendingReleases(testID string) uint64 {
	if tr == nil || strings.TrimSpace(testID) == "" {
		return 0
	}
	prefix := "quota-release:" + testID + ":"
	tr.terminalRetryMu.Lock()
	if tr.quotaRaiseSeq == nil {
		tr.quotaRaiseSeq = make(map[string]uint64)
	}
	tr.quotaRaiseSeq[testID]++
	seq := tr.quotaRaiseSeq[testID]
	for key := range tr.pendingQuotaReleases {
		if strings.HasPrefix(key, prefix) {
			delete(tr.pendingQuotaReleases, key)
		}
	}
	tr.terminalRetryMu.Unlock()
	return seq
}

func (tr *TestRunner) setWorkerQuotaRaiseSeqMin(testID string, minSeq uint64) uint64 {
	if tr == nil || strings.TrimSpace(testID) == "" {
		return 0
	}
	tr.terminalRetryMu.Lock()
	if tr.quotaRaiseSeq == nil {
		tr.quotaRaiseSeq = make(map[string]uint64)
	}
	if minSeq > tr.quotaRaiseSeq[testID] {
		tr.quotaRaiseSeq[testID] = minSeq
	}
	seq := tr.quotaRaiseSeq[testID]
	tr.terminalRetryMu.Unlock()
	return seq
}

func (tr *TestRunner) recordQuotaKnownUpdatedAt(testID string, unixNano int64) int64 {
	if tr == nil || strings.TrimSpace(testID) == "" || unixNano <= 0 {
		return 0
	}
	tr.terminalRetryMu.Lock()
	if tr.quotaKnownUpdatedAtUnixNano == nil {
		tr.quotaKnownUpdatedAtUnixNano = make(map[string]int64)
	}
	if unixNano > tr.quotaKnownUpdatedAtUnixNano[testID] {
		tr.quotaKnownUpdatedAtUnixNano[testID] = unixNano
	}
	recorded := tr.quotaKnownUpdatedAtUnixNano[testID]
	tr.terminalRetryMu.Unlock()
	return recorded
}

func (tr *TestRunner) quotaKnownUpdatedAtFor(testID string) int64 {
	if tr == nil || strings.TrimSpace(testID) == "" {
		return 0
	}
	tr.terminalRetryMu.Lock()
	recorded := tr.quotaKnownUpdatedAtUnixNano[testID]
	tr.terminalRetryMu.Unlock()
	return recorded
}

func (tr *TestRunner) clearQuotaKnownUpdatedAt(testID string) {
	if tr == nil || strings.TrimSpace(testID) == "" {
		return
	}
	tr.terminalRetryMu.Lock()
	delete(tr.quotaKnownUpdatedAtUnixNano, testID)
	tr.terminalRetryMu.Unlock()
}

func (tr *TestRunner) nextQuotaRaiseSeqPreview(testID string) uint64 {
	if tr == nil || strings.TrimSpace(testID) == "" {
		return 0
	}
	tr.terminalRetryMu.Lock()
	seq := tr.quotaRaiseSeq[testID] + 1
	tr.terminalRetryMu.Unlock()
	return seq
}

func (tr *TestRunner) recordPrimaryQuotaRaiseSeq(testID string, clientSeq uint64) uint64 {
	if tr == nil || strings.TrimSpace(testID) == "" {
		return 0
	}
	tr.terminalRetryMu.Lock()
	if tr.primaryQuotaRaiseSeq == nil {
		tr.primaryQuotaRaiseSeq = make(map[string]uint64)
	}
	next := tr.primaryQuotaRaiseSeq[testID] + 1
	if clientSeq > next {
		next = clientSeq
	}
	tr.primaryQuotaRaiseSeq[testID] = next
	tr.terminalRetryMu.Unlock()
	return next
}

func (tr *TestRunner) primaryQuotaRaiseSeqFor(testID string) uint64 {
	if tr == nil || strings.TrimSpace(testID) == "" {
		return 0
	}
	tr.terminalRetryMu.Lock()
	seq := tr.primaryQuotaRaiseSeq[testID]
	tr.terminalRetryMu.Unlock()
	return seq
}

func (tr *TestRunner) reserveRuntimeQuotaOffLock(ctx context.Context, testID string, previousReserved int, previousWindowEnd *time.Time, targetCeiling int, targetWindowEnd *time.Time) (runtimeQuotaAdjustment, error) {
	adj := runtimeQuotaAdjustment{
		testID:            testID,
		previousReserved:  previousReserved,
		previousWindowEnd: cloneTimePtr(previousWindowEnd),
	}
	if tr == nil || testID == "" {
		return adj, nil
	}
	needsRaise := targetCeiling > previousReserved
	needsWindowExtend := targetWindowEnd != nil && !targetWindowEnd.IsZero() &&
		(previousWindowEnd == nil || targetWindowEnd.After(*previousWindowEnd))
	if !needsRaise && !needsWindowExtend {
		return adj, nil
	}
	if tr.runnerExecutionSlot() >= 1 && tr.scaleOutEnabled {
		adj.workerSlot = tr.runnerExecutionSlot()
		if tr.leadership != nil {
			_, adj.executionGeneration = tr.leadership.executionLeaseTerm()
		}
		if tr.peerCommandCaller == nil {
			return adj, fmt.Errorf("%w: primary quota peer command caller is not configured", errPrimaryControllerUnavailable)
		}
		var resp runQuotaResponse
		status, err := tr.peerCommandCaller(ctx, 0, "reserve-run-quota", reserveRunQuotaRequest{
			TestID:              testID,
			NewReservedVUsers:   max(previousReserved, targetCeiling),
			NewWindowEndAt:      targetWindowEnd,
			WorkerSlot:          adj.workerSlot,
			ExecutionGeneration: adj.executionGeneration,
			RaiseSeq:            tr.nextQuotaRaiseSeqPreview(testID),
		}, &resp, internalCommandMaxBodyBytes)
		if err != nil || status >= http.StatusInternalServerError || status == http.StatusServiceUnavailable {
			// An ambiguous RPC failure may have already committed on Primary before
			// timing out; advance RaiseSeq so concurrent/pending shrinks cannot send
			// a stale pre-raise sequence number.
			tr.bumpQuotaRaiseSeqAndClearPendingReleases(testID)
			tr.clearQuotaKnownUpdatedAt(testID)
			cause := err
			if cause == nil {
				cause = fmt.Errorf("primary controller returned HTTP %d", status)
			}
			return adj, fmt.Errorf("%w: %v", errPrimaryControllerUnavailable, cause)
		}
		if status >= http.StatusBadRequest {
			msg := strings.TrimSpace(resp.ErrorMessage)
			if msg == "" {
				msg = fmt.Sprintf("quota reservation failed with status %d", status)
			}
			return adj, fmt.Errorf("%s", msg)
		}
		if !resp.Accepted {
			return adj, fmt.Errorf("VUser scale admission blocked: %s", firstNonEmpty(resp.ErrorMessage, "project quota limit reached"))
		}
		// Supersede queued background shrink retries only once the raise/extend commits.
		seq := tr.bumpQuotaRaiseSeqAndClearPendingReleases(testID)
		if resp.RaiseSeq > seq {
			seq = tr.setWorkerQuotaRaiseSeqMin(testID, resp.RaiseSeq)
		}
		adj.raiseSeq = seq
		if resp.UpdatedAtUnixNano > 0 {
			adj.knownUpdatedAtUnixNano = tr.recordQuotaKnownUpdatedAt(testID, resp.UpdatedAtUnixNano)
		} else {
			adj.knownUpdatedAtUnixNano = tr.quotaKnownUpdatedAtFor(testID)
		}
		adj.applied = true
		adj.usedPrimaryRPC = true
		tr.mu.Lock()
		if cur := tr.tests[testID]; cur != nil && !isTerminalTestStatus(cur.Status) {
			if resp.ReservedVUsers > cur.reservedVUsers {
				cur.reservedVUsers = resp.ReservedVUsers
			} else if targetCeiling > cur.reservedVUsers {
				cur.reservedVUsers = targetCeiling
			}
			if resp.WindowEndAt != nil {
				cur.reservedWindowEndAt = cloneTimePtr(resp.WindowEndAt)
			} else if targetWindowEnd != nil {
				cur.reservedWindowEndAt = cloneTimePtr(targetWindowEnd)
			}
		}
		tr.mu.Unlock()
		return adj, nil
	}
	if tr.scaleOutEnabled && tr.runnerExecutionSlot() == 0 && tr.durableExecutionFence {
		quotaStore, ok := tr.testStore.(testQuotaReservationPersistence)
		if !ok {
			return adj, nil
		}
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			return adj, err
		}
		var (
			held bool
			res  *storage.TestQuotaReservation
		)
		err = tr.trackDurableWrite(func() error {
			var writeErr error
			held, res, writeErr = quotaStore.ResizeTestQuotaReservationIfLeaseHeld(ctx, term.ownerID, term.generation, testID, max(previousReserved, targetCeiling), targetWindowEnd)
			return writeErr
		})
		if err != nil {
			if errors.Is(err, storage.ErrTestQuotaReservationNotFound) {
				// Synthetic test fixtures without a pre-existing quota row do not fail local writes.
				return adj, nil
			}
			return adj, err
		}
		if !held {
			return adj, errNotExecutionLeader
		}
		adj.executionGeneration = term.generation
		if res != nil {
			// Supersede queued background shrink retries only once the raise/extend commits.
			tr.bumpQuotaRaiseSeqAndClearPendingReleases(testID)
			tr.clearQuotaKnownUpdatedAt(testID)
			adj.applied = true
			tr.mu.Lock()
			if cur := tr.tests[testID]; cur != nil && !isTerminalTestStatus(cur.Status) {
				cur.reservedVUsers = res.ReservedVUsers
				if res.WindowEndAt != nil {
					cur.reservedWindowEndAt = cloneTimePtr(res.WindowEndAt)
				}
			}
			tr.mu.Unlock()
		}
	}
	return adj, nil
}

func (tr *TestRunner) releaseRuntimeQuotaAdjustmentOffLock(ctx context.Context, adj runtimeQuotaAdjustment, floorVUsers int) error {
	return tr.releaseRuntimeQuotaAdjustmentWithWindowPolicyOffLock(ctx, adj, floorVUsers, true)
}

func (tr *TestRunner) releaseRuntimeQuotaAdjustmentWithWindowPolicyOffLock(ctx context.Context, adj runtimeQuotaAdjustment, floorVUsers int, updateWindowEnd bool) error {
	if tr == nil || !adj.applied || strings.TrimSpace(adj.testID) == "" {
		return nil
	}
	if floorVUsers < 0 {
		floorVUsers = 0
	}
	var restoredWindowEnd *time.Time
	if updateWindowEnd {
		restoredWindowEnd = adj.previousWindowEnd
	}
	if adj.usedPrimaryRPC && tr.runnerExecutionSlot() != 0 && tr.peerCommandCaller != nil {
		workerSlot := adj.workerSlot
		execGen := adj.executionGeneration
		if workerSlot == 0 {
			workerSlot = tr.runnerExecutionSlot()
		}
		if execGen == 0 && tr.leadership != nil {
			_, execGen = tr.leadership.executionLeaseTerm()
		}
		knownUpdatedAt := adj.knownUpdatedAtUnixNano
		if latestKnown := tr.quotaKnownUpdatedAtFor(adj.testID); latestKnown > knownUpdatedAt {
			knownUpdatedAt = latestKnown
		}
		var resp runQuotaResponse
		status, err := tr.peerCommandCaller(ctx, 0, "release-run-quota", releaseRunQuotaRequest{
			TestID:                 adj.testID,
			TargetReservedVUsers:   max(0, adj.previousReserved),
			FloorVUsers:            floorVUsers,
			RestoredWindowEndAt:    restoredWindowEnd,
			UpdateWindowEnd:        updateWindowEnd,
			WorkerSlot:             workerSlot,
			ExecutionGeneration:    execGen,
			RaiseSeq:               adj.raiseSeq,
			KnownUpdatedAtUnixNano: knownUpdatedAt,
		}, &resp, internalCommandMaxBodyBytes)
		if err != nil {
			tr.clearQuotaKnownUpdatedAt(adj.testID)
			slog.Warn("release-run-quota RPC to primary failed", "test_id", adj.testID, "floor_vusers", floorVUsers, "error", err)
			return err
		}
		if status != http.StatusOK || !resp.Accepted {
			if resp.UpdatedAtUnixNano > 0 {
				tr.recordQuotaKnownUpdatedAt(adj.testID, resp.UpdatedAtUnixNano)
			} else {
				tr.clearQuotaKnownUpdatedAt(adj.testID)
			}
			msg := firstNonEmpty(resp.ErrorMessage, fmt.Sprintf("primary release-run-quota returned HTTP %d", status))
			slog.Warn("release-run-quota rejected by primary", "test_id", adj.testID, "floor_vusers", floorVUsers, "status", status, "error", msg)
			if resp.ErrorCode == "reservation_conflict" {
				return storage.ErrTestQuotaReservationConflict
			}
			return fmt.Errorf("%s", msg)
		}
		if !resp.ReservationMissing {
			if resp.UpdatedAtUnixNano > 0 {
				tr.recordQuotaKnownUpdatedAt(adj.testID, resp.UpdatedAtUnixNano)
			}
			tr.mu.Lock()
			if cur := tr.tests[adj.testID]; cur != nil && !isTerminalTestStatus(cur.Status) {
				cur.reservedVUsers = resp.ReservedVUsers
				if updateWindowEnd {
					cur.reservedWindowEndAt = cloneTimePtr(resp.WindowEndAt)
				}
			}
			tr.mu.Unlock()
		}
		return nil
	}
	if tr.scaleOutEnabled && tr.runnerExecutionSlot() == 0 && tr.durableExecutionFence {
		quotaStore, ok := tr.testStore.(testQuotaReservationPersistence)
		if !ok {
			return nil
		}
		term, err := tr.captureExecutionLeaseTerm()
		if err != nil {
			slog.Warn("capture primary lease term failed during quota release", "test_id", adj.testID, "error", err)
			return err
		}
		var (
			held          bool
			res           *storage.TestQuotaReservation
			priorReserved = -1
		)
		if reader, okR := tr.testStore.(interface {
			GetTestQuotaReservation(ctx context.Context, testID string) (*storage.TestQuotaReservation, error)
		}); okR && reader != nil {
			if existing, getErr := reader.GetTestQuotaReservation(ctx, adj.testID); getErr == nil && existing != nil {
				priorReserved = existing.ReservedVUsers
			}
		}
		err = tr.trackDurableWrite(func() error {
			var writeErr error
			if tr.durableExecutionFence && (adj.usedPrimaryRPC || adj.workerSlot >= 1) && adj.executionGeneration == 0 {
				return errNotExecutionLeader
			}
			if workerStore, okW := tr.testStore.(workerFencedQuotaReleasePersistence); okW && workerStore != nil && adj.executionGeneration > 0 {
				held, res, writeErr = workerStore.ReleaseTestQuotaReservationFloorForWorkerTermIfLeaseHeld(
					ctx, term.ownerID, term.generation, adj.testID,
					adj.workerSlot, adj.executionGeneration,
					max(0, adj.previousReserved), floorVUsers, restoredWindowEnd, updateWindowEnd,
				)
				return writeErr
			}
			if tr.durableExecutionFence && (adj.usedPrimaryRPC || adj.workerSlot >= 1) {
				return fmt.Errorf("durable store does not support worker-term-fenced quota release")
			}
			held, res, writeErr = quotaStore.ReleaseTestQuotaReservationFloorIfLeaseHeld(
				ctx, term.ownerID, term.generation, adj.testID,
				max(0, adj.previousReserved), floorVUsers, restoredWindowEnd, updateWindowEnd,
			)
			return writeErr
		})
		if err != nil {
			if errors.Is(err, storage.ErrTestQuotaReservationNotFound) {
				reduced := false
				tr.mu.Lock()
				if cur := tr.tests[adj.testID]; cur != nil && !isTerminalTestStatus(cur.Status) {
					target := max(0, max(adj.previousReserved, floorVUsers))
					if target < cur.reservedVUsers {
						cur.reservedVUsers = target
						reduced = true
					}
					if updateWindowEnd {
						cur.reservedWindowEndAt = cloneTimePtr(restoredWindowEnd)
					}
				}
				tr.mu.Unlock()
				if reduced {
					go tr.promotePendingTests()
				}
				return nil
			}
			slog.Warn("durable quota reservation release failed", "test_id", adj.testID, "floor_vusers", floorVUsers, "error", err)
			return err
		}
		if !held {
			slog.Warn("durable quota reservation release lost primary leadership", "test_id", adj.testID, "floor_vusers", floorVUsers)
			return errNotExecutionLeader
		}
		if res != nil {
			tr.mu.Lock()
			if cur := tr.tests[adj.testID]; cur != nil {
				if priorReserved < 0 || cur.reservedVUsers > priorReserved {
					priorReserved = cur.reservedVUsers
				}
				if !isTerminalTestStatus(cur.Status) {
					cur.reservedVUsers = res.ReservedVUsers
					if updateWindowEnd {
						cur.reservedWindowEndAt = cloneTimePtr(res.WindowEndAt)
					}
				}
			}
			tr.mu.Unlock()
			if priorReserved >= 0 && res.ReservedVUsers < priorReserved {
				go tr.promotePendingTests()
			}
		}
	}
	return nil
}

func (tr *TestRunner) releaseRuntimeQuotaAdjustmentBestEffort(adj runtimeQuotaAdjustment, floorVUsers int, updateWindowEnd bool) {
	_ = tr.releaseRuntimeQuotaAdjustmentWithRetry(adj, floorVUsers, updateWindowEnd)
}

type pendingQuotaReleaseRetry struct {
	adj             runtimeQuotaAdjustment
	floorVUsers     int
	updateWindowEnd bool
	seq             uint64
	raiseSeq        uint64
}

func (tr *TestRunner) newShutdownBoundContext() (context.Context, context.CancelFunc) {
	opCtx, cancelOp := context.WithCancel(context.Background())
	if shutdownDone := tr.shutdownDone(); shutdownDone != nil {
		go func() {
			select {
			case <-shutdownDone:
				cancelOp()
			case <-opCtx.Done():
			}
		}()
	}
	return opCtx, cancelOp
}

func (tr *TestRunner) releaseRuntimeQuotaAdjustmentWithRetry(adj runtimeQuotaAdjustment, floorVUsers int, updateWindowEnd bool) error {
	if tr == nil || !adj.applied || strings.TrimSpace(adj.testID) == "" {
		return nil
	}
	var (
		retryTerms []executionLeaseTerm
		captured   executionLeaseTerm
		capErr     error
	)
	if tr.leadership != nil {
		captured, capErr = tr.captureExecutionLeaseTerm()
		if adj.executionGeneration == 0 {
			if adj.usedPrimaryRPC {
				if adj.workerSlot == 0 {
					adj.workerSlot = tr.runnerExecutionSlot()
				}
				if capErr == nil {
					adj.executionGeneration = captured.generation
				}
			} else if tr.runnerExecutionSlot() == 0 && capErr == nil {
				adj.executionGeneration = captured.generation
			}
		}
	}
	if tr.durableExecutionFence {
		sameSlot := adj.workerSlot == tr.runnerExecutionSlot() || (tr.runnerExecutionSlot() == 0 && !adj.usedPrimaryRPC)
		if capErr != nil || !captured.valid() || (sameSlot && adj.executionGeneration > 0 && captured.generation != adj.executionGeneration) {
			return errNotExecutionLeader
		}
		retryTerms = []executionLeaseTerm{captured}
	}
	tr.terminalRetryMu.Lock()
	capturedRaiseSeq := tr.quotaRaiseSeq[adj.testID]
	tr.terminalRetryMu.Unlock()
	if adj.raiseSeq == 0 {
		adj.raiseSeq = capturedRaiseSeq
	}
	opCtx, cancelOp := tr.newShutdownBoundContext()
	defer cancelOp()
	err := tr.releaseRuntimeQuotaAdjustmentWithWindowPolicyOffLock(opCtx, adj, floorVUsers, updateWindowEnd)
	if err != nil {
		if errors.Is(err, storage.ErrTestQuotaReservationConflict) || errors.Is(err, errNotExecutionLeader) {
			return err
		}
		retryKey := fmt.Sprintf("quota-release:%s:%d:%d", adj.testID, adj.workerSlot, adj.executionGeneration)
		tr.terminalRetryMu.Lock()
		if tr.quotaRaiseSeq[adj.testID] != capturedRaiseSeq {
			tr.terminalRetryMu.Unlock()
			return err
		}
		if tr.pendingQuotaReleases == nil {
			tr.pendingQuotaReleases = make(map[string]pendingQuotaReleaseRetry)
		}
		if tr.terminalRetrying == nil {
			tr.terminalRetrying = make(map[string]struct{})
		}
		entry, exists := tr.pendingQuotaReleases[retryKey]
		if !exists {
			entry = pendingQuotaReleaseRetry{
				adj:             adj,
				floorVUsers:     floorVUsers,
				updateWindowEnd: updateWindowEnd,
				seq:             1,
				raiseSeq:        capturedRaiseSeq,
			}
			entry.adj.previousWindowEnd = cloneTimePtr(adj.previousWindowEnd)
		} else {
			entry.seq++
			entry.raiseSeq = capturedRaiseSeq
			if adj.executionGeneration > entry.adj.executionGeneration {
				entry.adj.executionGeneration = adj.executionGeneration
			}
			entry.adj.usedPrimaryRPC = entry.adj.usedPrimaryRPC || adj.usedPrimaryRPC
			if adj.previousReserved >= 0 && (entry.adj.previousReserved < 0 || adj.previousReserved < entry.adj.previousReserved) {
				entry.adj.previousReserved = adj.previousReserved
			}
			if floorVUsers < entry.floorVUsers {
				entry.floorVUsers = floorVUsers
			}
			if updateWindowEnd {
				if !entry.updateWindowEnd {
					entry.updateWindowEnd = true
					entry.adj.previousWindowEnd = cloneTimePtr(adj.previousWindowEnd)
				} else if adj.previousWindowEnd == nil {
					entry.adj.previousWindowEnd = nil
				} else if entry.adj.previousWindowEnd != nil && adj.previousWindowEnd.Before(*entry.adj.previousWindowEnd) {
					entry.adj.previousWindowEnd = cloneTimePtr(adj.previousWindowEnd)
				}
			}
		}
		tr.pendingQuotaReleases[retryKey] = entry
		spawn := false
		if _, running := tr.terminalRetrying[retryKey]; !running {
			if tr.executionSlotRetryAllowed(retryTerms...) {
				tr.terminalRetrying[retryKey] = struct{}{}
				spawn = true
			} else {
				delete(tr.pendingQuotaReleases, retryKey)
			}
		}
		tr.terminalRetryMu.Unlock()
		if !spawn {
			return err
		}

		retryTestID := adj.testID
		go func() {
			delay := executionPlanRetryInitialDelay
			runAttempt := func() (done bool) {
				unlockScaleQuota := tr.lockTestScaleQuota(retryTestID)
				defer unlockScaleQuota()
				tr.terminalRetryMu.Lock()
				snap, ok := tr.pendingQuotaReleases[retryKey]
				if !ok || tr.quotaRaiseSeq[retryTestID] != snap.raiseSeq {
					delete(tr.pendingQuotaReleases, retryKey)
					delete(tr.terminalRetrying, retryKey)
					tr.terminalRetryMu.Unlock()
					return true
				}
				snap.adj.previousWindowEnd = cloneTimePtr(snap.adj.previousWindowEnd)
				tr.terminalRetryMu.Unlock()

				curFloor := snap.floorVUsers
				tr.mu.RLock()
				if cur := tr.tests[snap.adj.testID]; cur != nil {
					if liveFloor := activeAndRampFloorVUsersLocked(cur); liveFloor > curFloor {
						curFloor = liveFloor
					}
				}
				tr.mu.RUnlock()
				opCtx, cancelOp := tr.newShutdownBoundContext()
				relErr := tr.releaseRuntimeQuotaAdjustmentWithWindowPolicyOffLock(opCtx, snap.adj, curFloor, snap.updateWindowEnd)
				cancelOp()
				if relErr == nil || errors.Is(relErr, storage.ErrTestQuotaReservationConflict) {
					tr.terminalRetryMu.Lock()
					if cur, still := tr.pendingQuotaReleases[retryKey]; !still || cur.seq == snap.seq || tr.quotaRaiseSeq[retryTestID] != cur.raiseSeq {
						delete(tr.pendingQuotaReleases, retryKey)
						delete(tr.terminalRetrying, retryKey)
						tr.terminalRetryMu.Unlock()
						return true
					}
					tr.terminalRetryMu.Unlock()
					// A newer tighter quota release merged while the previous one ran; re-run promptly.
					delay = executionPlanRetryInitialDelay
					return false
				}
				slog.Warn("terminal transition retry failed", "test_id", retryKey, "transition", "release runtime quota reservation", "error", relErr)
				if !durableBackgroundRetryable(relErr) || errors.Is(relErr, errNotExecutionLeader) {
					tr.terminalRetryMu.Lock()
					delete(tr.pendingQuotaReleases, retryKey)
					delete(tr.terminalRetrying, retryKey)
					tr.terminalRetryMu.Unlock()
					return true
				}
				delay = min(delay*2, executionPlanRetryMaxDelay)
				return false
			}
			for {
				if !tr.executionSlotRetryAllowed(retryTerms...) || !tr.waitExecutionSlotRetry(delay, retryTerms...) {
					tr.terminalRetryMu.Lock()
					delete(tr.pendingQuotaReleases, retryKey)
					delete(tr.terminalRetrying, retryKey)
					tr.terminalRetryMu.Unlock()
					return
				}
				if runAttempt() {
					return
				}
			}
		}()
	}
	return err
}
