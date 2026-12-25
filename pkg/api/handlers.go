package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
	"github.com/jasonczech/apexload/pkg/buildinfo"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/internal/importreview"
	"github.com/jasonczech/apexload/pkg/runcontract"
	"github.com/jasonczech/apexload/pkg/scrub"
	"github.com/jasonczech/apexload/pkg/storage"
	"github.com/jasonczech/apexload/pkg/telemetry"
)

// requireExecutionLeader writes a 503 and returns false when this replica does
// not hold the HA execution lease, so execution-mutating endpoints become
// read-only on non-leader replicas. It is always a pass when election is off.
func (s *Server) requireExecutionLeader(w http.ResponseWriter) bool {
	if s.isExecutionLeader() {
		return true
	}
	writeNotExecutionLeader(w, "", nil)
	return false
}

func (s *Server) requirePrimaryExecutionLeader(w http.ResponseWriter) bool {
	if !s.requireExecutionLeader(w) {
		return false
	}
	if s != nil && s.runner != nil && s.runner.runnerExecutionSlot() != 0 {
		writeOwnerSlotMismatchConflict(w, errPrimarySlotRequired.Error())
		return false
	}
	return true
}

func (s *Server) scaleOutPrimaryFencingEnabled() bool {
	return s != nil && s.scaleOutEnabled && s.runner != nil && s.runner.durableExecutionFence
}

func requireScaleOutPrimaryLeader(s *Server, w http.ResponseWriter) bool {
	if s == nil || !s.scaleOutEnabled {
		return true
	}
	return s.requirePrimaryExecutionLeader(w)
}

func captureScaleOutPrimaryTermForHandler(s *Server, w http.ResponseWriter) (executionLeaseTerm, bool) {
	if s == nil || s.runner == nil {
		writeNotExecutionLeader(w, "", errNotExecutionLeader)
		return executionLeaseTerm{}, false
	}
	term, termErr := s.runner.captureExecutionLeaseTerm()
	if termErr != nil {
		writeNotExecutionLeader(w, "", termErr)
		return executionLeaseTerm{}, false
	}
	return term, true
}

func writeScaleOutFencedMutationNotHeld(w http.ResponseWriter) {
	writeNotExecutionLeader(w, "", errNotExecutionLeader)
}

func (s *Server) testStatusForRoutingError(id string) string {
	if s == nil || s.runner == nil {
		return ""
	}
	if test, ok := s.runner.GetTestSummary(id); ok && test != nil {
		return test.Status
	}
	return ""
}

func writeControlSlotOrLeaderError(w http.ResponseWriter, defaultStatus int, err error) {
	switch {
	case errors.Is(err, errNotExecutionLeader):
		writeNotExecutionLeader(w, "", err)
	case errors.Is(err, errWrongExecutionSlot), errors.Is(err, errPrimarySlotRequired):
		writeOwnerSlotMismatchConflict(w, err.Error())
	default:
		writeError(w, defaultStatus, err.Error())
	}
}

// notExecutionLeaderMessage is requireExecutionLeader's answer.
const notExecutionLeaderMessage = "this controller replica is not the active execution leader; retry against the active controller"

const (
	// notExecutionLeaderCode is the machine-readable code of every answer a
	// replica that is not the admitted execution leader (a follower, or the
	// lease holder still recovering) gives a request only the leader serves.
	notExecutionLeaderCode = "not_execution_leader"
	// notExecutionLeaderRetryAfterSeconds is that answer's Retry-After: a
	// retry may reach the leader behind the same address, and a takeover
	// admits its leader within seconds of acquiring the lease.
	notExecutionLeaderRetryAfterSeconds = 1
)

// closeConnectionOnNonLeader asks the client to drop its connection after a
// non-leader refusal. A keep-alive connection through the active Service stays
// with the pod it was opened to: when a crashed leader restarts in place it
// keeps receiving that client's requests and refusing them, although the
// EndpointSlice already names the successor (local certification test T14: a
// minute of 503s). A new connection is routed to the current endpoint.
func closeConnectionOnNonLeader(w http.ResponseWriter) {
	w.Header().Set("Connection", "close")
}

// writeNotExecutionLeader answers a request this replica refuses because it
// is not the admitted execution leader (HA-11): 503 with Retry-After and code
// not_execution_leader, so a client can tell it from a server fault, plus
// test_id when one is given. It is a designed refusal, not an error: the
// access log records it at INFO with its code (accessLogLevel), never as an
// internal server error. cause is the error that ended the request, or nil
// for a plain leader check. A cause that says more than errNotExecutionLeader
// (a fenced write refused for an expired or unclaimed execution epoch, which
// can also happen on the leader) is logged at INFO, scrubbed, under the
// request's ref, so the client's generic answer can be traced; otherwise the
// line is DEBUG.
// plainNotExecutionLeaderCause reports whether cause says only that this
// controller does not lead: nil, errNotExecutionLeader (or an error with its
// text), or a join of such errors. Anything wrapping it with more detail is a
// fenced refusal, which the leader itself can give.
func plainNotExecutionLeaderCause(cause error) bool {
	if cause == nil || cause == errNotExecutionLeader || cause.Error() == errNotExecutionLeader.Error() {
		return true
	}
	joined, ok := cause.(interface{ Unwrap() []error })
	if !ok {
		return false
	}
	parts := joined.Unwrap()
	for _, part := range parts {
		if part != nil && !plainNotExecutionLeaderCause(part) {
			return false
		}
	}
	return len(parts) > 0
}

func writeNotExecutionLeader(w http.ResponseWriter, testID string, cause error) {
	ref := errorReferenceFor(w)
	plain := plainNotExecutionLeaderCause(cause)
	if !plain {
		slog.Info("refused a request only the execution leader serves", "ref", ref, "code", notExecutionLeaderCode,
			"detail", scrub.Value(cause.Error(), scrub.Policy{}))
	} else {
		slog.Debug("refused a request only the execution leader serves: this controller is not the admitted execution leader",
			"ref", ref, "code", notExecutionLeaderCode)
	}
	w.Header().Set("Retry-After", strconv.Itoa(notExecutionLeaderRetryAfterSeconds))
	if plain {
		// A fenced write the leader itself refuses keeps its connection: the
		// client is already talking to the right replica.
		closeConnectionOnNonLeader(w)
	}
	body := map[string]string{"error": notExecutionLeaderMessage, "code": notExecutionLeaderCode}
	if testID != "" {
		body["test_id"] = testID
	}
	writeJSON(w, http.StatusServiceUnavailable, body)
}

func (s *Server) handleCreateTest(w http.ResponseWriter, r *http.Request) {
	if !s.requirePrimaryExecutionLeader(w) {
		return
	}
	var req CreateTestRequest
	if !decodeJSONBodyRefusingUnknownRuntimeSettings(w, r, &req) {
		return
	}
	req.clientAuthoredRuntime = true
	ignoredRuntimeFields := ignoredRuntimeFieldsForRequest(req.RuntimeSettings, req.Groups)
	// Normalized before the keyed-create digest, so a retry spelling the
	// same choice differently is the same request.
	req.TelemetryAcceptancePolicyID = strings.TrimSpace(req.TelemetryAcceptancePolicyID)
	req.TelemetryBudgetPolicyID = strings.TrimSpace(req.TelemetryBudgetPolicyID)
	actorType, actorSubject, actorDisplayName := s.resolveAuditActor(r)
	req.creationActor = testCreationActor{Type: actorType, Subject: actorSubject, DisplayName: actorDisplayName}

	// An Idempotency-Key makes a run create (such as a queued run's revised
	// copy) retry-safe under receipt contract 1: a retry returns the run the
	// first attempt created, as it is now.
	receipt, ok := s.claimTestCreate(w, r, &req, ignoredRuntimeFields)
	if !ok {
		return
	}
	defer receipt.release()
	receipt.markAttempted()
	if receipt != nil {
		if err := storage.CheckAuthoringReceiptFault(storage.AuthoringReceiptFaultPostClaimPreResourceInsert, storage.AuthoringPurposeTestCreate, receipt.resourceID()); err != nil {
			receipt.outcomeUnknown = true
			writeAuthoringIdempotencyError(w, http.StatusServiceUnavailable, "test_create_outcome_unknown", "the run create's outcome is unknown; retry with the same Idempotency-Key, which returns the run if it was created")
			return
		}
	}
	test, err := s.runner.CreateTest(req)
	if err != nil && errors.Is(err, errTestIdentityCollision) && receipt.adoptsExisting() {
		// An earlier attempt with this key created the run, but its response
		// (and receipt completion) was lost.
		s.replayTestCreate(w, r, receipt, ignoredRuntimeFields)
		return
	}
	if err != nil && receipt != nil {
		if errors.Is(err, errTestIdentityCollision) {
			// A caller-chosen run ID is never adopted: nothing proves the
			// run there is this key's.
			writeAuthoringIdempotencyError(w, http.StatusConflict, "test_identity_in_use", "a run with requested_test_id already exists; read it by that ID before creating another")
			return
		}
		if receipt.derivedID && !s.durableTestAbsent(receipt.resourceID()) {
			// The key fixed this run's ID, so a run there (or an unreadable
			// store) means the failure may have followed the commit: answer
			// as unknown so the client keeps the key, never as a refusal it
			// may rotate, and let its retry resume the receipt at once. A
			// caller-chosen ID proves nothing and keeps the original error.
			receipt.outcomeUnknown = true
			writeAuthoringIdempotencyError(w, http.StatusServiceUnavailable, "test_create_outcome_unknown", "the run create's outcome is unknown; retry with the same Idempotency-Key, which returns the run if it was created")
			return
		}
	}
	if err != nil {
		if errors.Is(err, errServiceAccountRuntimeSecretWrite) {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		if errors.Is(err, errTestIDOwnedByAnotherProject) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, errRunPolicyStoreUnavailable) {
			writeError(w, http.StatusServiceUnavailable, "analysis policy store unavailable")
			return
		}
		if errors.Is(err, errRunPolicyConfiguration) || errors.Is(err, errSlotPlacementConflict) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if receipt != nil {
		if err := storage.CheckAuthoringReceiptFault(storage.AuthoringReceiptFaultPostResourceInsertPreBinding, storage.AuthoringPurposeTestCreate, test.ID); err != nil {
			receipt.outcomeUnknown = true
			writeAuthoringIdempotencyError(w, http.StatusServiceUnavailable, "test_create_outcome_unknown", "the run create's outcome is unknown; retry with the same Idempotency-Key, which returns the run if it was created")
			return
		}
	}
	receipt.complete("")
	if receipt != nil {
		if err := storage.CheckAuthoringReceiptFault(storage.AuthoringReceiptFaultPostCommitDroppedResponse, storage.AuthoringPurposeTestCreate, test.ID); err != nil {
			writeAuthoringIdempotencyError(w, http.StatusServiceUnavailable, "test_create_outcome_unknown", "the run create's outcome is unknown; retry with the same Idempotency-Key, which returns the run if it was created")
			return
		}
	}
	s.recordAuditEvent(r, "test.create", "success", "test", test.ID, test.ProjectID, map[string]any{"name": test.Name, "status": test.Status})
	markAuthoringReceiptVersion(w, receipt)
	s.decorateManagedTestsScaleOut(r.Context(), test)
	response := maskManagedTest(test)
	if response != nil {
		response.IgnoredRuntimeFields = ignoredRuntimeFields
	}
	writeJSON(w, http.StatusCreated, response)
}

// claimTestCreate claims a run create's Idempotency-Key, if any, and fixes
// the run ID to the receipt's. ok is false when a response was written: a
// refusal, or the replay of an earlier attempt's run.
func (s *Server) claimTestCreate(w http.ResponseWriter, r *http.Request, req *CreateTestRequest, ignoredRuntimeFields []string) (*authoringCreateAttempt, bool) {
	if len(r.Header.Values("Idempotency-Key")) > 0 {
		if version, valid := authoringReceiptVersionRequested(r); valid && version != storage.AuthoringReceiptOutcomeLegacy {
			writeAuthoringIdempotencyError(w, http.StatusBadRequest, "idempotency_receipt_version_unsupported", "run creates support receipt contract 1 only")
			return nil, false
		}
	}
	fingerprint, err := testCreateReceiptFingerprint(*req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	projectID := normalizeProjectID(req.ProjectID)
	if authorized, scoped := authorizedProjectFromRequest(r); scoped {
		projectID = authorized
	}
	attempt, outcome := s.claimAuthoringCreate(w, r, storage.AuthoringPurposeTestCreate, "test", projectID, req.RequestedTestID, fingerprint)
	switch outcome {
	case authoringCreateHandled:
		return nil, false
	case authoringCreateReplay:
		s.replayTestCreate(w, r, attempt, ignoredRuntimeFields)
		return nil, false
	}
	if attempt == nil {
		return nil, true
	}
	attempt.absent = s.durableTestAbsent
	if strings.TrimSpace(req.RequestedTestID) == "" {
		req.RequestedTestID = attempt.resourceID()
	} else if !attempt.derivedID && !attempt.resumed && s.durableTestPresent(attempt.resourceID()) {
		// Run creates never overwrite: whatever this attempt does, the run
		// already at the caller's ID is not its creation.
		attempt.cannotHaveCreated = true
	}
	if attempt.adoptsExisting() {
		if _, found := s.runner.GetTest(attempt.resourceID()); found {
			s.replayTestCreate(w, r, attempt, ignoredRuntimeFields)
			attempt.release()
			return nil, false
		}
	}
	return attempt, true
}

func (s *Server) handleEstimateTest(w http.ResponseWriter, r *http.Request) {
	var req CreateTestRequest
	if !decodeJSONBodyRefusingUnknownRuntimeSettings(w, r, &req) {
		return
	}

	estimate, err := s.runner.EstimateDraftCapacity(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, estimate)
}

func (s *Server) handlePreflightTest(w http.ResponseWriter, r *http.Request) {
	var req LaunchPreflightRequest
	if !decodeJSONBodyRefusingUnknownRuntimeSettings(w, r, &req) {
		return
	}

	preflight, err := s.runner.PreflightLaunch(req)
	if err != nil {
		// Preflight judges the run's telemetry policy choices as its create
		// would: a failed policy read is retryable (503) and an unusable
		// policy is a conflict (409), not a malformed request.
		if errors.Is(err, errRunPolicyStoreUnavailable) {
			writeError(w, http.StatusServiceUnavailable, "analysis policy store unavailable")
			return
		}
		if errors.Is(err, errRunPolicyConfiguration) || errors.Is(err, errSlotPlacementConflict) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, preflight)
}

func (s *Server) handleListTests(w http.ResponseWriter, r *http.Request) {
	summary, activeOnly, limit, offset, ok := parseTestListOptions(w, r)
	if !ok {
		return
	}
	applicationID := r.URL.Query().Get("application_id")
	releaseID := r.URL.Query().Get("release_id")
	scenarioID := r.URL.Query().Get("scenario_id")
	projectID := r.URL.Query().Get("project_id")
	var folderID *string
	if r.URL.Query().Has("folder_id") {
		value := r.URL.Query().Get("folder_id")
		folderID = &value
	}
	projectID = s.projectIDForFolderFilter(r, projectID, folderID)
	// List responses have never exposed full interval history: maskManagedTests
	// removes it after the runner snapshot is built. Always use the summary page
	// path so a list request does not deep-clone thousands of rich history points
	// per retained run only to discard them immediately. The bounded default also
	// prevents an omitted limit from materializing every retained run at once.
	tests, total := s.runner.listTestSummaryPage(testSummaryListQuery{
		projectID:     projectID,
		folderID:      folderID,
		applicationID: applicationID,
		releaseID:     releaseID,
		scenarioID:    scenarioID,
		activeOnly:    activeOnly,
		limit:         limit,
		offset:        offset,
	})
	masked := maskManagedTests(tests)
	s.decorateManagedTestsScaleOut(r.Context(), masked...)
	writeJSON(w, http.StatusOK, map[string]any{
		"tests":   masked,
		"count":   len(masked),
		"total":   total,
		"limit":   limit,
		"offset":  offset,
		"summary": summary,
	})
}

const (
	defaultTestListLimit = 200
	maxTestListLimit     = 2000
)

func parseTestListOptions(w http.ResponseWriter, r *http.Request) (summary bool, activeOnly bool, limit int, offset int, ok bool) {
	limit = defaultTestListLimit
	query := r.URL.Query()
	for name, target := range map[string]*bool{"summary": &summary, "active_only": &activeOnly} {
		if raw := query.Get(name); raw != "" {
			parsed, err := strconv.ParseBool(raw)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid "+name)
				return false, false, 0, 0, false
			}
			*target = parsed
		}
	}
	if raw := query.Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > maxTestListLimit {
			writeError(w, http.StatusBadRequest, "invalid limit")
			return false, false, 0, 0, false
		}
		limit = parsed
	}
	if raw := query.Get("offset"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			writeError(w, http.StatusBadRequest, "invalid offset")
			return false, false, 0, 0, false
		}
		offset = parsed
	}
	return summary, activeOnly, limit, offset, true
}

func isActiveTestListStatus(status string) bool {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "RESERVED", "QUEUED", "PENDING", "INITIALIZING", "STARTING", "SHAKEOUT", "SHAKEOUT_REVIEW", "RUNNING", "PAUSED", "STOPPING":
		return true
	default:
		return false
	}
}

func sortTestList(tests []*ManagedTest) {
	sort.SliceStable(tests, func(i, j int) bool {
		if tests[i] == nil {
			return false
		}
		if tests[j] == nil {
			return true
		}
		activeI := isActiveTestListStatus(tests[i].Status)
		activeJ := isActiveTestListStatus(tests[j].Status)
		if activeI != activeJ {
			return activeI
		}
		if tests[i].CreatedAt.Equal(tests[j].CreatedAt) {
			return tests[i].ID < tests[j].ID
		}
		return tests[i].CreatedAt.After(tests[j].CreatedAt)
	})
}

func (s *Server) handleGetTest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	opts, ok := managedTestMaskOptionsFromQuery(w, r.URL.Query())
	if !ok {
		return
	}
	var test *ManagedTest
	if opts.IncludeHistory {
		test, ok = s.runner.GetTest(id)
	} else {
		test, ok = s.runner.GetTestSummary(id)
	}
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	masked := maskManagedTestWithOptions(test, opts)
	s.decorateManagedTestsScaleOut(r.Context(), masked)
	writeJSON(w, http.StatusOK, masked)
}

func (s *Server) handleGetTestManifest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	manifest, err := s.runner.GetTestManifest(id)
	if err != nil {
		if strings.Contains(err.Error(), "test not found") {
			writeError(w, http.StatusNotFound, "test not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, maskTestRunManifest(manifest))
}

func (s *Server) handleStartTest(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	id := r.PathValue("id")
	var req StartTestOptions
	if !decodeOptionalJSONBodyAllowingUnknownFields(w, r, &req) {
		return
	}
	actorType, actorSubject, actorDisplayName := s.resolveAuditActor(r)
	req.actor = testCreationActor{Type: actorType, Subject: actorSubject, DisplayName: actorDisplayName}
	req.traceContext = telemetry.Detach(r.Context())
	if err := s.runner.StartTestWithOptions(id, req); err != nil {
		if errors.Is(err, errRecoverySpareRequiresPodReservations) {
			if test, ok := s.runner.GetTest(id); ok {
				s.recordAuditEvent(r, "capacity.placement.reject", "blocked", "test", id, test.ProjectID, map[string]any{"reason": "recovery_spare_requires_pod_reservations"})
			}
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": err.Error(), "code": "recovery_spare_requires_pod_reservations",
				"test_id": id, "override_available": false,
			})
			return
		}
		var windowErr *LaunchWindowConflictError
		if errors.As(err, &windowErr) {
			if test, ok := s.runner.GetTest(id); ok {
				s.recordAuditEvent(r, "capacity.launch_window.reject", "blocked", "test", id, test.ProjectID, map[string]any{
					"reason": "launch_window_conflict", "blocking_conflicts": windowErr.Conflicts,
				})
			}
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":              windowErr.Error(),
				"code":               "launch_window_conflict",
				"test_id":            id,
				"blocking_conflicts": windowErr.Conflicts,
				"override_available": false,
			})
			return
		}
		var placementErr *StartPlacementConflictError
		if errors.As(err, &placementErr) {
			if test, ok := s.runner.GetTest(id); ok {
				s.recordAuditEvent(r, "capacity.placement.reject", "blocked", "test", id, test.ProjectID, map[string]any{
					"reason": "generator_placement_conflict", "blocking_conflicts": placementErr.Conflicts,
				})
			}
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":              placementErr.Error(),
				"code":               "generator_placement_conflict",
				"test_id":            id,
				"blocking_conflicts": placementErr.Conflicts,
				"override_available": false,
			})
			return
		}
		var capacityErr *CapacityShortfallError
		if errors.As(err, &capacityErr) {
			if test, ok := s.runner.GetTest(id); ok {
				s.recordAuditEvent(r, "capacity.placement.reject", "blocked", "test", id, test.ProjectID, capacityShortfallAuditDetails(capacityErr.Advisory, req.OverrideCapacityShortfall))
			}
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":              capacityErr.Error(),
				"code":               "capacity_shortfall",
				"test_id":            id,
				"capacity_advisory":  capacityErr.Advisory,
				"override_available": true,
			})
			return
		}
		var browserDensityErr *BrowserDensityGateError
		if errors.As(err, &browserDensityErr) {
			if test, ok := s.runner.GetTest(id); ok {
				s.recordAuditEvent(r, "capacity.browser_density.reject", "blocked", "test", id, test.ProjectID, browserDensityGateAuditDetails(browserDensityErr.Advisory))
			}
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":              browserDensityErr.Error(),
				"code":               "browser_density_release_gate",
				"test_id":            id,
				"capacity_advisory":  browserDensityErr.Advisory,
				"override_available": false,
			})
			return
		}
		var shakeoutErr *ScriptShakeoutGateError
		if errors.As(err, &shakeoutErr) {
			if test, ok := s.runner.GetTest(id); ok {
				s.recordAuditEvent(r, "test.script_shakeout.review", "blocked", "test", id, test.ProjectID, map[string]any{"status": test.Status, "error": test.Error, "report": shakeoutErr.Report})
			}
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":              shakeoutErr.Error(),
				"code":               "script_shakeout_failed",
				"test_id":            id,
				"status":             "shakeout_review",
				"script_shakeout":    shakeoutErr.Report,
				"override_available": true,
				"cancel_available":   true,
			})
			return
		}
		if startAdmissionTemporarilyUnavailable(err) {
			writeStartAdmissionTemporarilyUnavailable(w, id, err)
			return
		}
		if errors.Is(err, errWrongExecutionSlot) || errors.Is(err, errPrimarySlotRequired) {
			if slotMismatchShouldStampHeader(s.runner, s.testStatusForRoutingError(id)) {
				writeOwnerSlotMismatchConflict(w, err.Error())
			} else {
				writeError(w, http.StatusConflict, err.Error())
			}
			return
		}
		if errors.Is(err, errPreparationInProgress) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "code": "preparation_in_progress", "test_id": id})
			return
		}
		if errors.Is(err, errPreparationAbortedTermRotation) {
			// Final for this preparation (its ready loop fails it): no
			// Retry-After. A new preparation can be created.
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "code": "preparation_aborted_term_rotation", "test_id": id})
			return
		}
		if errors.Is(err, errNoUsableGenerator) {
			writeNoUsableGenerator(w, id, err)
			return
		}
		if errors.Is(err, errNotExecutionLeader) {
			// The term this start captured ended while it was evaluated (a
			// rotation, an idle term release, a lost lease): not a bad request.
			writeExecutionTermEnded(w, s.runner.leadership, id)
			return
		}
		if errors.Is(err, errSlotPlacementConflict) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	test, ok := s.waitForStartResponseState(id)
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	s.decorateManagedTestsScaleOut(r.Context(), test)
	switch strings.ToUpper(strings.TrimSpace(test.Status)) {
	case "PENDING":
		details := map[string]any{"status": test.Status, "pending_reason": test.PendingReason, "queue_position": test.QueuePosition}
		s.recordAuditEvent(r, "test.start", "pending", "test", id, test.ProjectID, details)
		deferAction := "capacity.fair_share.defer"
		pendingMsg := "test queued until project capacity is available"
		if strings.Contains(strings.ToLower(strings.TrimSpace(test.PendingReason)), "controller capacity") {
			deferAction = "controller_scaleout.capacity.defer"
			pendingMsg = test.PendingReason
		} else if reason := strings.TrimSpace(test.PendingReason); reason != "" {
			pendingMsg = reason
		}
		s.recordAuditEvent(r, deferAction, "blocked", "test", id, test.ProjectID, details)
		writeJSON(w, http.StatusOK, map[string]any{
			"status":         "pending",
			"test_id":        id,
			"pending_reason": test.PendingReason,
			"message":        pendingMsg,
			"test":           maskManagedTest(test),
		})
		return
	case "INITIALIZING":
		details := map[string]any{"status": test.Status}
		s.recordAuditEvent(r, "test.start", "accepted", "test", id, test.ProjectID, details)
		writeJSON(w, http.StatusAccepted, map[string]any{
			"status":  "initializing",
			"test_id": id,
			"test":    maskManagedTest(test),
		})
		return
	case "RUNNING", "PAUSED":
		s.recordAuditEvent(r, "test.start", "success", "test", id, test.ProjectID, map[string]any{"status": test.Status})
		writeJSON(w, http.StatusOK, map[string]any{"status": "started", "test_id": id, "test": maskManagedTest(test)})
		return
	case "COMPLETE":
		// Very short and iteration-bounded runs can legitimately finish before the
		// synchronous response window closes. Report the authoritative terminal
		// state instead of pretending the run is still starting.
		s.recordAuditEvent(r, "test.start", "success", "test", id, test.ProjectID, map[string]any{"status": test.Status})
		writeJSON(w, http.StatusOK, map[string]any{"status": "complete", "test_id": id, "test": maskManagedTest(test)})
		return
	case "FAILED":
		s.recordAuditEvent(r, "test.start", "failure", "test", id, test.ProjectID, map[string]any{"status": test.Status})
		writeError(w, http.StatusInternalServerError, firstNonEmpty(test.Error, "test failed during startup"))
		return
	case "ABORTED":
		s.recordAuditEvent(r, "test.start", "failure", "test", id, test.ProjectID, map[string]any{"status": test.Status})
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":   "test was aborted before execution started",
			"status":  "aborted",
			"test_id": id,
			"test":    maskManagedTest(test),
		})
		return
	default:
		s.recordAuditEvent(r, "test.start", "failure", "test", id, test.ProjectID, map[string]any{"status": test.Status})
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":   "test did not enter a runnable state",
			"status":  strings.ToLower(strings.TrimSpace(test.Status)),
			"test_id": id,
			"test":    maskManagedTest(test),
		})
		return
	}
}

const startResponseStateTimeout = 750 * time.Millisecond

func (s *Server) waitForStartResponseState(id string) (*ManagedTest, bool) {
	deadline := time.Now().Add(startResponseStateTimeout)
	for {
		test, ok := s.runner.GetTest(id)
		if !ok {
			return nil, false
		}
		if s.runner != nil && s.runner.scaleOutEnabled && test.executionSlot != s.runner.runnerExecutionSlot() && managedTestEffectivePlacementState(test) == "in_window" {
			return test, true
		}
		if test.Status != "INITIALIZING" || time.Now().After(deadline) {
			return test, true
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func capacityShortfallAuditDetails(advisory *CapacityAdvisory, overrideRequested bool) map[string]any {
	details := map[string]any{
		"reason":             "capacity_shortfall",
		"override_requested": overrideRequested,
	}
	if advisory == nil {
		return details
	}
	details["total_vusers"] = advisory.TotalVUsers
	details["recommended_generators"] = advisory.RecommendedGenerators
	details["available_generators"] = advisory.AvailableGenerators
	details["shortfall_generators"] = advisory.ShortfallGenerators
	details["requires_override"] = advisory.RequiresOverride
	details["availability_source"] = advisory.AvailabilitySource
	if len(advisory.Warnings) > 0 {
		details["warnings"] = append([]string(nil), advisory.Warnings...)
	}
	return details
}

func browserDensityGateAuditDetails(advisory *CapacityAdvisory) map[string]any {
	details := map[string]any{
		"reason": "browser_density_release_gate",
	}
	if advisory == nil {
		return details
	}
	details["browser_vusers"] = advisory.BrowserVUsers
	details["max_browser_canary_vusers_per_generator"] = advisory.MaxBrowserCanaryVUsersPerGenerator
	details["browser_density_tier"] = advisory.BrowserDensityTier
	details["browser_density_release_gate"] = advisory.BrowserDensityReleaseGate
	details["browser_benchmark_evidence_attached"] = advisory.BrowserBenchmarkEvidenceAttached
	details["browser_density_override_requested"] = advisory.BrowserDensityOverrideRequested
	if len(advisory.Warnings) > 0 {
		details["warnings"] = append([]string(nil), advisory.Warnings...)
	}
	return details
}

func (s *Server) writeComparisonBaselineError(w http.ResponseWriter, err error) {
	if errors.Is(err, errNotExecutionLeader) {
		writeNotExecutionLeader(w, "", err)
		return
	}
	if errors.Is(err, errPrimarySlotRequired) {
		writeOwnerSlotMismatchConflict(w, err.Error())
		return
	}
	if errors.Is(err, errWrongExecutionSlot) || strings.Contains(err.Error(), "post-window completed placement state") {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if strings.Contains(err.Error(), "test not found") {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeError(w, http.StatusBadRequest, err.Error())
}

// OpenAPI-Responses: 400, 404, 409, 503
func (s *Server) handlePinComparisonBaseline(w http.ResponseWriter, r *http.Request) {
	if !s.requirePrimaryExecutionLeader(w) {
		return
	}
	id := r.PathValue("id")
	test, err := s.runner.PinComparisonBaseline(id)
	if err != nil {
		s.writeComparisonBaselineError(w, err)
		return
	}
	s.recordAuditEvent(r, "test.comparison_baseline.pin", "success", "test", id, test.ProjectID, map[string]any{"name": test.Name, "scenario_id": test.ScenarioID, "baseline_pinned": test.BaselinePinned})
	s.decorateManagedTestsScaleOut(r.Context(), test)
	writeJSON(w, http.StatusOK, maskManagedTest(test))
}

// OpenAPI-Responses: 400, 404, 409, 503
func (s *Server) handleUnpinComparisonBaseline(w http.ResponseWriter, r *http.Request) {
	if !s.requirePrimaryExecutionLeader(w) {
		return
	}
	id := r.PathValue("id")
	test, err := s.runner.UnpinComparisonBaseline(id)
	if err != nil {
		s.writeComparisonBaselineError(w, err)
		return
	}
	s.recordAuditEvent(r, "test.comparison_baseline.unpin", "success", "test", id, test.ProjectID, map[string]any{"name": test.Name, "scenario_id": test.ScenarioID, "baseline_pinned": test.BaselinePinned})
	s.decorateManagedTestsScaleOut(r.Context(), test)
	writeJSON(w, http.StatusOK, maskManagedTest(test))
}

// runStopRecordRetryMessage is the client message of a stop, abort or CI
// abort answered 503 because the run's interrupted hold, or who stopped a
// held run, could not be recorded yet.
const runStopRecordRetryMessage = "the run's interrupted hold or who stopped it could not be recorded yet; retry the request"

// writeRunStopRecordRetry answers a stop, abort or CI abort that failed with
// errRunAdoptionHoldStopRetry: 503 with Retry-After and code
// run_stop_record_retry. The store's failure is logged under the ref, never
// sent to the client; prefix (the CI abort's "failed to abort CI run: ")
// leads the generic message.
func writeRunStopRecordRetry(w http.ResponseWriter, prefix string, err error) {
	w.Header().Set("Retry-After", "5")
	ref := logServerError(w, http.StatusServiceUnavailable, err, "code", "run_stop_record_retry")
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{
		"error": prefix + runStopRecordRetryMessage,
		"code":  "run_stop_record_retry",
		"ref":   ref,
	})
}

// writeStopError answers a failed stop or abort: a stop of a run whose
// interrupted hold, or a held run's stopped-by actor, could not be written
// yet (503 with Retry-After, its cause logged under a ref), or one that
// reached a replica that is not the execution leader (503), is retryable;
// anything else is a bad request, as before.
func writeStopError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errRunAdoptionHoldStopRetry):
		writeRunStopRecordRetry(w, "", err)
	case errors.Is(err, errStartAdmissionEvidenceStale):
		writeScaleOutUnavailable(w, true, "test_lifecycle_transition_in_progress", 1, err.Error())
	case errors.Is(err, errNotExecutionLeader):
		writeNotExecutionLeader(w, "", err)
	case errors.Is(err, errWrongExecutionSlot), errors.Is(err, errPrimarySlotRequired):
		writeOwnerSlotMismatchConflict(w, err.Error())
	default:
		writeError(w, http.StatusBadRequest, err.Error())
	}
}

func (s *Server) handleStopTest(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	id := r.PathValue("id")
	actorType, actorSubject, actorDisplayName := s.resolveAuditActor(r)
	if err := s.runner.StopTestAsActor(id, testCreationActor{Type: actorType, Subject: actorSubject, DisplayName: actorDisplayName}); err != nil {
		writeStopErrorForTest(w, s.runner, s.testStatusForRoutingError(id), err)
		return
	}
	projectID := ""
	status := "stopping"
	if test, ok := s.runner.GetTest(id); ok {
		projectID = test.ProjectID
		status = strings.ToLower(strings.TrimSpace(test.Status))
		if status == "" {
			status = "stopping"
		}
	}
	s.recordAuditEvent(r, "test.stop", "success", "test", id, projectID, nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": status, "test_id": id, "stop_requested": true})
}

func (s *Server) handleAbortTest(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	id := r.PathValue("id")
	actorType, actorSubject, actorDisplayName := s.resolveAuditActor(r)
	if err := s.runner.AbortTestAsActor(id, testCreationActor{Type: actorType, Subject: actorSubject, DisplayName: actorDisplayName}); err != nil {
		writeStopErrorForTest(w, s.runner, s.testStatusForRoutingError(id), err)
		return
	}
	projectID := ""
	status := "stopping"
	if test, ok := s.runner.GetTest(id); ok {
		projectID = test.ProjectID
		status = strings.ToLower(strings.TrimSpace(test.Status))
		if status == "" {
			status = "stopping"
		}
	}
	s.recordAuditEvent(r, "test.abort", "success", "test", id, projectID, nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": status, "test_id": id, "abort_requested": true})
}

// OpenAPI-Responses: 400, 409, 503
func (s *Server) handlePauseTest(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	id := r.PathValue("id")
	if err := s.runner.PauseTest(id); err != nil {
		writeControlSlotOrLeaderErrorForTest(w, s.runner, s.testStatusForRoutingError(id), http.StatusBadRequest, err)
		return
	}
	projectID := ""
	if test, ok := s.runner.GetTest(id); ok {
		projectID = test.ProjectID
	}
	s.recordAuditEvent(r, "test.pause", "success", "test", id, projectID, nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "paused", "test_id": id})
}

// OpenAPI-Responses: 400, 409, 503
func (s *Server) handleResumeTest(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	id := r.PathValue("id")
	if err := s.runner.ResumeTest(id); err != nil {
		writeControlSlotOrLeaderErrorForTest(w, s.runner, s.testStatusForRoutingError(id), http.StatusBadRequest, err)
		return
	}
	projectID := ""
	if test, ok := s.runner.GetTest(id); ok {
		projectID = test.ProjectID
	}
	s.recordAuditEvent(r, "test.resume", "success", "test", id, projectID, nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "resumed", "test_id": id})
}

// OpenAPI-Responses: 409, 503
func (s *Server) handleDeleteTest(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	id := r.PathValue("id")
	canonicalID := s.runner.resolveTestID(id)
	projectID := ""
	name := ""
	status := ""
	testSlot := 0
	terminal := false
	if test, ok := s.runner.GetTest(id); ok {
		projectID = test.ProjectID
		name = test.Name
		status = test.Status
		testSlot = test.executionSlot
		terminal = isTerminalTestStatus(test.Status)
		if err := s.runner.checkTestDeletionAllowedBeforeExternalSync(test); err != nil {
			if errors.Is(err, errTestCurrentlyActive) {
				writeError(w, http.StatusNotFound, "test not found or currently active")
				return
			}
			if errors.Is(err, errWrongExecutionSlot) || errors.Is(err, errPrimarySlotRequired) {
				if s.runner.runnerExecutionSlot() == 0 && terminal && testSlot > 0 {
					writeError(w, http.StatusConflict, err.Error())
				} else {
					writeOwnerSlotMismatchConflict(w, err.Error())
				}
				return
			}
			writeError(w, http.StatusServiceUnavailable, "failed to verify test deletion readiness: "+err.Error())
			return
		}
		if metadata, metadataErr := decodeCIRunMetadata(test.MaterializationKey); metadataErr == nil && metadata.PublishCheck && s.runner.canSyncExternalBeforeDelete(test) {
			response, responseErr := s.buildCIRunResponse(r.Context(), test)
			if responseErr != nil {
				writeError(w, http.StatusBadGateway, "failed to prepare the required GitHub Check before deletion: "+responseErr.Error())
				return
			}
			if _, syncErr := s.syncCIGitHubCheck(r.Context(), test, metadata, response); syncErr != nil {
				writeError(w, http.StatusBadGateway, "failed to conclude the required GitHub Check before deletion: "+syncErr.Error())
				return
			}
		}
	}
	deleted, err := s.runner.DeleteTestWithError(canonicalID)
	if err != nil {
		if deleted {
			writeError(w, http.StatusInternalServerError, "test metadata was deleted but physical archive cleanup failed: "+err.Error())
			return
		}
		if errors.Is(err, errNotExecutionLeader) {
			writeNotExecutionLeader(w, "", err)
			return
		}
		if errors.Is(err, errPrimaryControllerUnavailable) {
			writeScaleOutUnavailable(w, true, "", 0, err.Error())
			return
		}
		if errors.Is(err, errWrongExecutionSlot) || errors.Is(err, errPrimarySlotRequired) {
			if s.runner.runnerExecutionSlot() == 0 && terminal && testSlot > 0 {
				writeError(w, http.StatusConflict, err.Error())
			} else {
				writeOwnerSlotMismatchConflict(w, err.Error())
			}
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to delete test: "+err.Error())
		return
	}
	if !deleted {
		writeError(w, http.StatusNotFound, "test not found or currently active")
		return
	}
	s.recordAuditEvent(r, "test.delete", "success", "test", id, projectID, map[string]any{"name": name, "status": status})
	writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
}

// handleGetMetrics answers 503 when a run's interval rows were pruned and
// its archive cannot be read (WP5.7).
//
// OpenAPI-Responses: 503
func (s *Server) handleGetMetrics(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	historySince, historyLimit, ok := liveMetricsHistoryWindowFromQuery(w, r.URL.Query())
	if !ok {
		return
	}
	test, ok, err := s.runner.GetTestMetricsWindowContext(r.Context(), id, historySince, historyLimit)
	if err != nil {
		writeIntervalHistoryUnavailable(w, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	if test.LiveMetrics == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"test_id": id,
			"status":  test.Status,
			"message": "no metrics available yet",
		})
		return
	}
	groupFilter := parseGroupFilterQuery(r.URL.Query())
	if groupFilter.Invalid {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("groups must contain at most %d names of at most %d bytes", maxGroupFilterNames, maxGroupFilterNameBytes))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"test_id": id,
		"status":  test.Status,
		"metrics": filterLiveMetricsForGroups(test.LiveMetrics, groupFilter),
		// Key the group-metrics history cache by the canonical test.ID, not the
		// request path value which may be a RefKey alias. DeleteTest cleans up the
		// cache by canonical id, so an alias-keyed entry would otherwise never be
		// evicted and leak for the process lifetime.
		"history": filterLiveMetricsHistoryForGroupsCached(test, test.History, groupFilter),
	})
}

func managedTestMaskOptionsFromQuery(w http.ResponseWriter, query url.Values) (managedTestMaskOptions, bool) {
	since, limit, ok := liveMetricsHistoryWindowFromQuery(w, query)
	if !ok {
		return managedTestMaskOptions{}, false
	}
	return managedTestMaskOptions{
		IncludeHistory:   queryIncludes(query, "history"),
		HistorySince:     since,
		HistoryLimit:     limit,
		IncludeSparkline: true,
	}, true
}

func liveMetricsHistoryWindowFromQuery(w http.ResponseWriter, query url.Values) (*time.Time, int, bool) {
	var since *time.Time
	if raw := strings.TrimSpace(query.Get("since")); raw != "" {
		parsed, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "since must be an RFC3339 timestamp")
			return nil, 0, false
		}
		since = &parsed
	}
	limit := 0
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return nil, 0, false
		}
		limit = parsed
	}
	return since, limit, true
}

func queryIncludes(query url.Values, token string) bool {
	token = strings.ToLower(strings.TrimSpace(token))
	for _, raw := range query["include"] {
		for _, part := range strings.Split(raw, ",") {
			if strings.ToLower(strings.TrimSpace(part)) == token {
				return true
			}
		}
	}
	return false
}

func (s *Server) handleGetLiveErrorEvidence(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	signature := strings.TrimSpace(r.URL.Query().Get("signature"))
	if signature == "" {
		writeError(w, http.StatusBadRequest, "signature is required")
		return
	}
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	limit := defaultLiveErrorEvidenceLimit
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed <= 0 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		limit = parsed
	}
	if summary, ok := s.runner.GetTestSummary(id); !ok || summary == nil {
		writeError(w, http.StatusNotFound, "test not found")
		return
	} else if !isTerminalTestStatus(summary.Status) && s.runner.leadership != nil {
		if !s.requireExecutionLeader(w) {
			return
		}
		if summary.executionSlot != s.runner.runnerExecutionSlot() {
			writeOwnerSlotMismatchConflict(w, errWrongExecutionSlot.Error())
			return
		}
	}
	evidence, ok := s.runner.ListLiveErrorEvidence(id, signature, action, limit)
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"test_id":   id,
		"signature": signature,
		"evidence":  evidence,
	})
}

// scriptCreateFingerprint is the request identity an Idempotency-Key binds:
// the create request as the client sent it.
type scriptCreateFingerprint struct {
	ProjectID                string     `json:"project_id,omitempty"`
	FolderID                 *string    `json:"folder_id,omitempty"`
	Script                   dsl.Script `json:"script"`
	SourceRecordingSessionID string     `json:"source_recording_session_id,omitempty"`
}

func (s *Server) handleCreateScript(w http.ResponseWriter, r *http.Request) {
	var wrapper struct {
		ProjectID string     `json:"project_id,omitempty"`
		FolderID  *string    `json:"folder_id,omitempty"`
		Script    dsl.Script `json:"script"`
		// SourceRecordingSessionID requests correlation-baseline capture. The
		// server accepts it only when the submitted action graph is an exact
		// deterministic conversion of that recording snapshot.
		SourceRecordingSessionID string `json:"source_recording_session_id,omitempty"`
	}
	if !decodeJSONBody(w, r, &wrapper) {
		return
	}
	script := &wrapper.Script
	// An import's record of the links it wrote is server-owned: a created
	// script, imported or not, never takes one from the request.
	stripImportLinkWrite(script)
	if _, batched := scriptBatch(script); batched {
		writeError(w, http.StatusConflict, "Save this JMeter import through the complete batch workflow")
		return
	}
	if wrapper.ProjectID != "" {
		script.ProjectID = wrapper.ProjectID
	}
	if wrapper.FolderID != nil {
		script.FolderID = wrapper.FolderID
	}
	if authorizedProjectID, scoped := authorizedProjectFromRequest(r); scoped {
		if err := bindDraftScriptProject(script, authorizedProjectID); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	// An Idempotency-Key makes an ordinary create retry-safe. A credential-
	// preserving import that claims a single-use import attestation is fenced
	// by that attestation instead; one without an attestation to claim uses
	// the receipt like any other create.
	var receipt *authoringCreateAttempt
	if !credentialPreservingImportClaimsAttestation(script) {
		attempt, outcome := s.claimAuthoringCreate(w, r, storage.AuthoringPurposeScriptCreate, "script", script.ProjectID, script.ID, authoringReceiptFingerprint{request: scriptCreateFingerprint(wrapper)})
		switch outcome {
		case authoringCreateHandled:
			return
		case authoringCreateReplay:
			s.replayScriptCreate(w, r, attempt)
			return
		}
		receipt = attempt
		if receipt != nil {
			receipt.absent = s.durableScriptAbsent
		}
		defer receipt.release()
		if receipt != nil && strings.TrimSpace(script.ID) == "" {
			script.ID = receipt.resourceID()
		}
	}
	// Resolve duplicate IDs before credential/source work. The durable insert
	// repeats this check atomically after validation to close concurrent creates.
	if strings.TrimSpace(script.ID) != "" && !(isCredentialPreservingImport(script) && importDraftAttestationToken(script) != "") {
		existing, exists, readErr := s.runner.scriptPrimaryIDForCreate(script.ID)
		if readErr != nil && !errors.Is(readErr, sql.ErrNoRows) {
			writeError(w, http.StatusServiceUnavailable, "script create admission unavailable")
			return
		}
		if exists && existing != nil {
			if isCIScriptSnapshot(existing) || normalizeProjectID(existing.ProjectID) != normalizeProjectID(script.ProjectID) {
				writeError(w, http.StatusNotFound, "script not found")
				return
			}
			if receipt.adoptsExisting() && existing.ID == receipt.resourceID() {
				// An earlier attempt with this key created the script but its
				// response (and receipt completion) was lost.
				s.replayScriptCreate(w, r, receipt)
				return
			}
			writeError(w, http.StatusConflict, "script ID already exists; use a conditioned update")
			return
		}
	}
	if err := validateScriptPlacement(s.store, script); err != nil {
		writeScriptPlacementError(w, err)
		return
	}
	if !s.requireDataPoolManageForLiveOutputs(w, r, script, nil) {
		return
	}
	if err := validateJavaVMParameterSafety(script); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var importAttestationClaim *importDraftAttestationClaim
	if isCredentialPreservingImport(script) {
		if importDraftAttestationToken(script) != "" {
			requestedName := script.Name
			requestedFolder := cloneStringPtr(script.FolderID)
			requestedProject := script.ProjectID
			var err error
			importAttestationClaim, err = s.claimImportDraftAttestation(r, script)
			if err != nil {
				if writeImportDraftBusy(w, err) {
					return
				}
				writeError(w, http.StatusConflict, "credential-preserving import draft is invalid or expired; run the import again")
				return
			} else {
				defer func() {
					if importAttestationClaim != nil {
						s.releaseImportDraftAttestation(importAttestationClaim)
					}
				}()
				if importAttestationClaim.Script == nil {
					writeError(w, http.StatusConflict, "credential-preserving import draft is invalid or expired; run the import again")
					return
				}
				script = importAttestationClaim.Script
				if strings.TrimSpace(requestedName) != "" {
					script.Name = requestedName
				}
				script.FolderID = requestedFolder
				script.ProjectID = requestedProject
				script, err = replaceUnavailableImportCredentialValues(script)
				if err != nil {
					writeError(w, http.StatusBadRequest, err.Error())
					return
				}
				script, err = preparePersistentImportedLibraryScript(
					script,
					nil,
					importAttestationClaim.Profile,
				)
				if err != nil {
					writeError(w, http.StatusBadRequest, err.Error())
					return
				}
				if strings.TrimSpace(script.ID) == "" {
					script.ID = protectedImportCreateScriptID(
						importAttestationClaim.Profile,
						importAttestationClaim.Token,
					)
				}
			}
		} else if scriptHasUnavailableImportCredentialValues(script) {
			writeError(w, http.StatusConflict, "credential-preserving import draft is invalid or expired; run the import again")
			return
		} else {
			s.discardImportDraftAttestation(r, script)
			sourceProfile := ""
			if script.Metadata != nil && script.Metadata.Import != nil {
				sourceProfile = script.Metadata.Import.Source
			}
			var err error
			script, err = preparePersistentImportedLibraryScript(script, nil, sourceProfile)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
	} else {
		var err error
		script, err = s.runner.prepareLibraryScript(script, nil)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	if issues := validateStoredExecutionScript(script); len(issues) > 0 {
		writeError(w, http.StatusBadRequest, strings.Join(issues, "; "))
		return
	}
	if scriptRequiresJavaVuserAuthoringApproval(script) {
		writeError(w, http.StatusConflict, "Java Vuser scripts must be saved through authoring-session review and approval")
		return
	}
	baseline, err := s.attestRecordingBaselineCaptureContext(
		r.Context(),
		script.ProjectID,
		script,
		wrapper.SourceRecordingSessionID,
		importAttestationClaim,
	)
	if err != nil {
		switch {
		case errors.Is(err, errRecordingCaptureVerificationUnavailable):
			writeError(w, http.StatusServiceUnavailable, err.Error())
		case errors.Is(err, errRecordingCaptureSourceNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		default:
			writeError(w, http.StatusConflict, err.Error())
		}
		return
	}

	var stored *StoredScript
	if importAttestationClaim != nil {
		if err := s.assertImportDraftAttestationOwned(importAttestationClaim); err != nil {
			writeError(w, http.StatusConflict, "credential-preserving import draft lease was lost; retry the save")
			return
		}
		stored, _, err = s.runner.CreateImportedScriptDurableReportingReplay(
			script,
			importAttestationClaim.Profile,
		)
	} else {
		receipt.markAttempted()
		if receipt.originalOutcome() {
			stored, err = s.runner.CreateScriptAuthoringDurableCompletingReceipt(script, receipt.completion())
			receipt.completedInTransaction = err == nil || errors.Is(err, storage.ErrAuthoringReceiptFaultPostCommit)
		} else {
			stored, err = s.runner.CreateScriptAuthoringDurable(script)
		}
		receipt.fail(err)
	}
	if err != nil {
		if errors.Is(err, storage.ErrAuthoringReceiptFaultPostCommit) && receipt != nil {
			_, _, _ = s.runner.GetScriptDurable(receipt.resourceID())
		}
		if writeAuthoringReceiptCreateError(w, err) {
			return
		}
		if errors.Is(err, errScriptAuthoringAlreadyExists) {
			if receipt.adoptsExisting() {
				s.replayScriptCreate(w, r, receipt)
				return
			}
			writeError(w, http.StatusConflict, "script ID already exists; use a conditioned update")
			return
		}
		if errors.Is(err, storage.ErrScriptAuthoringNotFound) {
			writeError(w, http.StatusNotFound, "script not found")
			return
		}
		if errors.Is(err, storage.ErrScriptRefKeyTaken) {
			writeError(w, http.StatusConflict, "script reference key is already in use; create the script without ref_key to get a new one")
			return
		}
		if errors.Is(err, storage.ErrScriptDataPoolLink) {
			// The pool was deleted between the pre-check and the write.
			writeError(w, http.StatusConflict, dataPoolLinkErrorText(err))
			return
		}
		// An unclassified failure may have committed; keep the receipt so a
		// retry adopts the script rather than reusing the key.
		if receipt != nil {
			receipt.outcomeUnknown = true
		}
		writeError(w, http.StatusInternalServerError, "failed to save script: "+err.Error())
		return
	}
	if importAttestationClaim != nil {
		if completeErr := s.completeImportDraftAttestation(importAttestationClaim); completeErr != nil {
			slog.Warn(
				"failed to finalize credential-preserving import draft session",
				"script_id", stored.ID,
				"error", completeErr,
			)
		}
		importAttestationClaim = nil
	}
	if baseline != nil {
		if err := s.persistRecordedBaselineCounted(stored.ID, baseline.source, stored.Script, baseline.observations, baseline.count()); err != nil {
			slog.Warn("failed to persist attested recorded baseline", "script_id", stored.ID, "error", err)
		}
	}
	receipt.complete(stored.ContentRevision)
	s.recordAuditEvent(r, "script.create", "success", "script", stored.ID, stored.ProjectID, map[string]any{"name": disclosureSafeScriptName(stored.Name, stored.Script), "folder_id": stored.FolderID})
	markAuthoringReceiptVersion(w, receipt)
	writeJSON(w, http.StatusCreated, viewStoredScript(stored))
}

// credentialPreservingImportClaimsAttestation reports whether the create will
// claim a single-use import attestation, which then fences retries.
func credentialPreservingImportClaimsAttestation(script *dsl.Script) bool {
	if !isCredentialPreservingImport(script) {
		return false
	}
	if importDraftAttestationToken(script) != "" {
		return true
	}
	return scriptHasUnavailableImportCredentialValues(script)
}

func (s *Server) handleListScripts(w http.ResponseWriter, r *http.Request) {
	archiveState, valid := archiveStateFilter(w, r)
	if !valid {
		return
	}
	projectID := r.URL.Query().Get("project_id")
	var folderID *string
	if r.URL.Query().Has("folder_id") {
		value := r.URL.Query().Get("folder_id")
		folderID = &value
	}
	projectID = s.projectIDForFolderFilter(r, projectID, folderID)
	var scripts []*StoredScript
	if projectID == "" && folderID == nil {
		scripts = s.runner.ListScriptsWithUsage()
	} else {
		scripts = s.runner.ListScriptsFiltered(projectID, folderID)
	}

	scripts = filterArchivedScripts(scripts, archiveState)

	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query != "" {
		needle := strings.ToLower(query)
		filtered := make([]*StoredScript, 0, len(scripts))
		for _, script := range scripts {
			if script == nil {
				continue
			}
			if strings.Contains(strings.ToLower(script.Name), needle) ||
				strings.Contains(strings.ToLower(script.ID), needle) ||
				strings.Contains(strings.ToLower(script.RefKey), needle) {
				filtered = append(filtered, script)
			}
		}
		scripts = filtered
	}
	// Pagination must never inherit Go map iteration order from the in-memory
	// runner. Use a complete, deterministic ordering so repeated replacement
	// searches cannot skip or duplicate records when timestamps are equal.
	sort.Slice(scripts, func(i, j int) bool {
		left, right := scripts[i], scripts[j]
		if left == nil || right == nil {
			return right == nil && left != nil
		}
		leftName, rightName := strings.ToLower(left.Name), strings.ToLower(right.Name)
		if leftName != rightName {
			return leftName < rightName
		}
		if left.Name != right.Name {
			return left.Name < right.Name
		}
		if left.RefKey != right.RefKey {
			return left.RefKey < right.RefKey
		}
		return left.ID < right.ID
	})
	total := len(scripts)
	response := map[string]any{"count": total}
	if r.URL.Query().Has("limit") || r.URL.Query().Has("offset") || query != "" {
		limit, offset := parseLimitOffsetQuery(r, 100)
		start := min(offset, total)
		end := min(start+limit, total)
		scripts = scripts[start:end]
		response["limit"] = limit
		response["offset"] = offset
	}
	if !s.scriptLibraryAssignments(w, scripts) {
		return
	}
	response["scripts"] = maskStoredScripts(scripts)
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) projectIDForFolderFilter(r *http.Request, projectID string, folderID *string) string {
	if strings.TrimSpace(projectID) != "" || folderID == nil || strings.TrimSpace(*folderID) == "" {
		return projectID
	}
	if authorizedProjectID, scoped := authorizedProjectFromRequest(r); scoped {
		return authorizedProjectID
	}
	if s.store != nil {
		if folder, err := s.store.GetFolder(strings.TrimSpace(*folderID)); err == nil && folder != nil {
			return normalizeProjectID(folder.ProjectID)
		}
	}
	return projectID
}

func (s *Server) handleGetScript(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	stored, _, admitted := s.loadScriptAuthoringRequest(w, r, id)
	if !admitted {
		return
	}
	if views, present := r.URL.Query()["view"]; present {
		if len(views) != 1 || views[0] != "authoring" {
			writeError(w, http.StatusBadRequest, "unsupported script view")
			return
		}
		if stored.AuthoringProjection == nil {
			writeError(w, http.StatusServiceUnavailable, "durable script content revisions unavailable")
			return
		}
		tag, tagErr := scriptAuthoringETag(stored.ContentRevision)
		if tagErr != nil {
			writeError(w, http.StatusServiceUnavailable, "durable script content revision unavailable")
			return
		}
		w.Header().Set("ETag", tag)
		w.Header().Set("Cache-Control", "private, no-store")
		writeJSON(w, http.StatusOK, stored.AuthoringProjection)
		return
	}
	if !s.scriptLibraryAssignments(w, []*StoredScript{stored}) {
		return
	}
	// This enriched representation includes independently changing usage and
	// joined names, so its authored nonce is not a byte-strong ETag.
	writeJSON(w, http.StatusOK, viewStoredScript(stored))
}

func (s *Server) handleValidateScript(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.runner != nil {
		s.runner.refreshScriptsForHARead(true)
	}
	script, ok := s.runner.GetScript(id)
	if !ok {
		writeError(w, http.StatusNotFound, "script not found")
		return
	}
	if !requireAuthorizedProjectMatch(w, r, script.ProjectID) {
		return
	}

	// Validate the durable revision when the store keeps one, and fail closed if
	// the script was deleted or reassigned across projects after the cache read.
	durable, found, err := s.runner.GetScriptAuthoringDurable(id)
	if errors.Is(err, errScriptAuthoringUnsupported) {
		binding := s.runner.secretBindingForScript(script.Script)
		resolver := s.runner.secretResolverForBinding(binding)
		response := buildScriptValidationResponse(id, script.Script, resolver)
		s.applyLinkedDataPoolReplayReadiness(&response, script.Script)
		s.attachValidationContext(r, &response, script.ProjectID, script.Script, binding, resolver)
		writeJSON(w, http.StatusOK, response)
		return
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, storage.ErrScriptAuthoringNotFound) {
			writeError(w, http.StatusNotFound, "script not found")
			return
		}
		slog.Warn("durable script read for validation failed", "script_id", id, "error", err)
		writeError(w, http.StatusServiceUnavailable, "script is temporarily unavailable")
		return
	}
	if !found || durable == nil || durable.Script == nil || durable.ID != script.ID || normalizeProjectID(durable.ProjectID) != normalizeProjectID(script.ProjectID) {
		writeError(w, http.StatusNotFound, "script not found")
		return
	}
	binding := s.runner.secretBindingForScript(durable.Script)
	resolver := s.runner.secretResolverForBinding(binding)
	response := buildScriptValidationResponse(id, durable.Script, resolver)
	response.ValidatedContentRevision = durable.ContentRevision
	s.applyLinkedDataPoolReplayReadiness(&response, durable.Script)
	s.attachValidationContext(r, &response, durable.ProjectID, durable.Script, binding, resolver)
	writeJSON(w, http.StatusOK, response)
}

// handleValidationContext answers the current validation context for a
// draft or stored script, without validating it, so an editor can tell
// whether a result it holds still describes the context it depended on.
func (s *Server) handleValidationContext(w http.ResponseWriter, r *http.Request) {
	var request struct {
		ProjectID string      `json:"project_id,omitempty"`
		FolderID  *string     `json:"folder_id,omitempty"`
		ScriptID  string      `json:"script_id,omitempty"`
		Script    *dsl.Script `json:"script,omitempty"`
		// ContentRevision, with script_id, is the stored revision the held
		// result validated; a newer one answers 409 rather than a context
		// computed for content the result never saw.
		ContentRevision string `json:"content_revision,omitempty"`
	}
	if !decodeJSONBody(w, r, &request) {
		return
	}
	var script *dsl.Script
	var projectID string
	switch {
	case request.Script != nil && strings.TrimSpace(request.ScriptID) == "":
		script = request.Script
		if request.ProjectID != "" {
			script.ProjectID = request.ProjectID
		}
		if request.FolderID != nil {
			script.FolderID = request.FolderID
		}
		if !s.bindValidationDraft(w, r, script) {
			return
		}
		scoped, err := s.draftForSecretBinding(script)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "the validation context is unavailable")
			return
		}
		script, projectID = scoped, script.ProjectID
	case request.Script == nil && strings.TrimSpace(request.ScriptID) != "":
		stored, found, err := s.runner.GetScriptAuthoringDurable(request.ScriptID)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "the script could not be read")
			return
		}
		// Another project's script is as hidden as a missing one.
		authorized, scoped := authorizedProjectFromRequest(r)
		if !found || stored == nil || stored.Script == nil || (scoped && normalizeProjectID(stored.ProjectID) != authorized) {
			writeError(w, http.StatusNotFound, "script not found")
			return
		}
		if revision := strings.TrimSpace(request.ContentRevision); revision != "" && revision != stored.ContentRevision {
			writeJSON(w, http.StatusConflict, AuthoringIdempotencyError{Error: "the stored script changed since the result was validated", Code: "validation_context_revision_changed"})
			return
		}
		script, projectID = stored.Script, stored.ProjectID
	default:
		writeError(w, http.StatusBadRequest, "exactly one of script and script_id is required")
		return
	}
	binding := s.runner.secretBindingForScript(script)
	validation, err := s.buildValidationContext(r.Context(), projectID, script, binding, s.runner.secretResolverForBinding(binding))
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "the validation context is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, validation)
}

// maxValidationFingerprintBytes bounds the opaque draft fingerprint a client
// may ask the controller to echo.
const maxValidationFingerprintBytes = 128

func validValidationFingerprint(value string) bool {
	if len(value) > maxValidationFingerprintBytes {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x21 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

func (s *Server) handleValidateDraftScript(w http.ResponseWriter, r *http.Request) {
	var wrapper struct {
		ProjectID string            `json:"project_id,omitempty"`
		FolderID  *string           `json:"folder_id,omitempty"`
		Script    dsl.Script        `json:"script"`
		Variables map[string]string `json:"variables,omitempty"`
		// Fingerprint is an opaque client digest of the submitted draft,
		// echoed as validated_fingerprint (at most 128 visible ASCII
		// characters, 0x21-0x7E: no spaces).
		Fingerprint string `json:"fingerprint,omitempty"`
	}
	if !decodeJSONBody(w, r, &wrapper) {
		return
	}
	if !validValidationFingerprint(wrapper.Fingerprint) {
		writeError(w, http.StatusBadRequest, "fingerprint must be at most 128 visible ASCII characters (0x21-0x7E, no spaces)")
		return
	}

	script := &wrapper.Script
	if wrapper.ProjectID != "" {
		script.ProjectID = wrapper.ProjectID
	}
	if wrapper.FolderID != nil {
		script.FolderID = wrapper.FolderID
	}
	if !s.bindValidationDraft(w, r, script) {
		return
	}

	// A draft whose ID could not be checked validates as an unsaved draft of
	// its project, without a context: the context's binding is unknown.
	scoped, scopeErr := s.draftForSecretBinding(script)
	binding := s.runner.secretBindingForScript(scoped)
	resolver := s.runner.secretResolverForBinding(binding)
	var executed *dsl.Script
	trusted := false
	if scopeErr == nil {
		executed, trusted = s.storedImportDraftForValidation(r, scoped)
	}
	var response scriptValidationResponse
	if trusted {
		response = buildScriptValidationResponseFromIssues(
			"",
			executed,
			wrapper.Variables,
			validateStoredExecutionScript(executed),
			resolver,
		)
		s.applyLinkedDataPoolReplayReadiness(&response, executed)
	} else {
		response = buildDraftScriptValidationResponseWithVariables(
			"",
			script,
			wrapper.Variables,
			resolver,
		)
		s.applyLinkedDataPoolReplayReadiness(&response, script)
	}
	response.ValidatedFingerprint = wrapper.Fingerprint
	if scopeErr == nil {
		s.attachValidationContext(r, &response, script.ProjectID, scoped, binding, resolver)
	}
	writeJSON(w, http.StatusOK, response)
}

// storedImportDraftForValidation resolves a draft of a saved
// credential-preserving import as a debug start of that saved script
// resolves the draft it carries (handleStartScriptDebugScript,
// resolveStoredReplayImportScript): an unchanged echo of the disclosure
// projection is the durable snapshot, and an edited one is reconciled against
// it. The start runs the result with its imported credentials and judges it
// with the stored-execution validator, which accepts a kept credential-bearing
// Java VM argument; validated as a plain draft, the masked copy would report a
// static issue the start never raises. scoped is the draft as
// draftForSecretBinding bound it, whose ID survives only when it names a
// stored script in the draft's own project. Whether an echo reconciles
// depends on the kept credential values, which GET /api/v1/scripts/{id}
// returns unmasked, so a caller that GET would refuse keeps the strict draft
// validation, which cannot tell a correct guess at them from a wrong one. Any
// other draft, and an edit the start would refuse, reports false and keeps the
// strict draft validation.
func (s *Server) storedImportDraftForValidation(r *http.Request, scoped *dsl.Script) (*dsl.Script, bool) {
	id := strings.TrimSpace(scoped.ID)
	if id == "" || s.runner == nil {
		return nil, false
	}
	s.runner.refreshScriptsForHARead(true)
	stored, ok := s.runner.GetScript(id)
	if !ok || stored == nil || stored.Script == nil || !isCredentialPreservingImport(stored.Script) ||
		normalizeProjectID(stored.ProjectID) != normalizeProjectID(scoped.ProjectID) ||
		!s.requestMayReadStoredScript(r, id) {
		return nil, false
	}
	candidate := cloneScriptDefinition(scoped)
	if candidate == nil {
		return nil, false
	}
	if candidate.Name == "" {
		candidate.Name = stored.Name
	}
	executed, trusted, err := resolveStoredReplayImportScript(candidate, stored.Script, s.runner.preservedImportEditOptions())
	if err != nil || !trusted {
		return nil, false
	}
	return executed, true
}

// requestMayReadStoredScript reports whether the caller of r may read the
// stored script id as GET /api/v1/scripts/{id} would let it: that route's own
// access requirement (accessRequirementForRequest), checked as the auth
// middleware checks it (authorizeAccessRequirement for the identity r
// authenticated as, or only the domain feature gate in an auth-bypass mode),
// so its project role, service-account scope and domain feature all apply.
// The check runs on a copy of r and writes nothing to the caller's response.
func (s *Server) requestMayReadStoredScript(r *http.Request, id string) bool {
	read := r.Clone(r.Context())
	read.Method = http.MethodGet
	read.URL.Path, read.URL.RawPath, read.URL.RawQuery = "/api/v1/scripts/"+id, "", ""
	read.Body, read.ContentLength = http.NoBody, 0
	read.SetPathValue("id", id)
	requirement, ok := accessRequirementForRequest(read)
	if !ok {
		return false
	}
	discarded := httptest.NewRecorder()
	if user, ok := AuthenticatedUserFromContext(r.Context()); ok && user != nil {
		account, _ := AuthenticatedServiceAccountFromContext(r.Context())
		return authorizeAccessRequirement(discarded, read, s.store, authResolution{User: user, ServiceAccount: account}, requirement)
	}
	return isAuthBypassMode(s.authSettingsForRequest().Mode) && domainFeatureAllowsRequest(discarded, read, s.store, requirement)
}

// bindValidationDraft binds a draft to the project its request was
// authorized for, as a draft save does, so its validation and context
// describe that project rather than the default one.
func (s *Server) bindValidationDraft(w http.ResponseWriter, r *http.Request, script *dsl.Script) bool {
	if authorized, scoped := authorizedProjectFromRequest(r); scoped {
		if err := bindDraftScriptProject(script, authorized); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return false
		}
	}
	return true
}

// draftForSecretBinding is the draft as its secrets and approval resolve:
// its ID selects a library assignment and an approval only when it names a
// stored script in the draft's own project, read durably (as the binding
// is), not from a replica's cache. Any other ID is dropped, so a draft cannot
// borrow another project's assignment, application secrets or approval
// state. A failed read returns the draft without its ID and the error.
func (s *Server) draftForSecretBinding(script *dsl.Script) (*dsl.Script, error) {
	id := strings.TrimSpace(script.ID)
	if id == "" || s.runner == nil {
		return script, nil
	}
	unbound := *script
	unbound.ID = ""
	stored, found, err := s.runner.GetScriptAuthoringDurable(id)
	if errors.Is(err, errScriptAuthoringUnsupported) {
		// A store without durable authoring reads has only the cache.
		cached, ok := s.runner.GetScript(id)
		stored, found, err = cached, ok, nil
	}
	if err != nil {
		return &unbound, err
	}
	if found && stored != nil && stored.ID == id && normalizeProjectID(stored.ProjectID) == normalizeProjectID(script.ProjectID) {
		return script, nil
	}
	return &unbound, nil
}

func (s *Server) handleMoveScript(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.runner != nil {
		s.runner.refreshScriptsForHARead(true)
	}
	stored, ok := s.runner.GetScript(id)
	if !ok {
		writeError(w, http.StatusNotFound, "script not found")
		return
	}
	if !requireAuthorizedProjectMatch(w, r, stored.ProjectID) {
		return
	}
	var req struct {
		FolderID *string `json:"folder_id"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	moved, err := s.runner.MoveScriptDurableInProject(id, req.FolderID, authorizedProjectOr(r, stored.ProjectID))
	if err != nil {
		if errors.Is(err, errScriptConcurrentChange) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to move script: "+err.Error())
		return
	}
	if !moved {
		writeError(w, http.StatusNotFound, "script not found")
		return
	}
	s.recordAuditEvent(r, "script.move", "success", "script", id, stored.ProjectID, map[string]any{"name": disclosureSafeScriptName(stored.Name, stored.Script), "folder_id": req.FolderID})
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "folder_id": req.FolderID})
}

// OpenAPI-Responses: 400, 404, 409, 503
func (s *Server) handleMoveTest(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	id := r.PathValue("id")
	test, ok := s.runner.GetTestSummary(id)
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	ownerSlot := managedTestEffectiveOwnerSlot(test)
	exemptSlotZeroTerminal := s.runner.runnerExecutionSlot() == 0 && isTerminalTestStatus(test.Status)
	if s.runner.leadership != nil && !exemptSlotZeroTerminal && ownerSlot != s.runner.runnerExecutionSlot() {
		writeOwnerSlotMismatchConflict(w, errWrongExecutionSlot.Error())
		return
	}
	var req struct {
		FolderID *string `json:"folder_id"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	moved, err := s.runner.MoveTestDurable(id, req.FolderID)
	if err != nil {
		if errors.Is(err, errNotExecutionLeader) {
			writeNotExecutionLeader(w, "", err)
			return
		}
		if errors.Is(err, errPrimaryControllerUnavailable) {
			writeScaleOutUnavailable(w, true, "", 0, err.Error())
			return
		}
		if errors.Is(err, errWrongExecutionSlot) {
			writeOwnerSlotMismatchConflict(w, err.Error())
			return
		}
		if errors.Is(err, storage.ErrMoveActiveWorkerTest) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to move test: "+err.Error())
		return
	}
	if !moved {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	s.recordAuditEvent(r, "test.move", "success", "test", id, test.ProjectID, map[string]any{"name": test.Name, "folder_id": req.FolderID})
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "folder_id": req.FolderID})
}

// OpenAPI-Responses: 400, 409, 503
func (s *Server) handleScaleVUsers(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	id := r.PathValue("id")
	var req struct {
		Group        string `json:"group"`
		Action       string `json:"action,omitempty"`
		TargetVUsers int    `json:"target_vusers"`
		RampDuration string `json:"ramp_duration,omitempty"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.Group == "" {
		writeError(w, http.StatusBadRequest, "group name is required")
		return
	}
	if req.TargetVUsers < 0 {
		writeError(w, http.StatusBadRequest, "target_vusers must be non-negative")
		return
	}
	action := strings.TrimSpace(req.Action)
	if action == "" {
		action = "run"
	}
	if action != "run" && action != "pause" && action != "stop" {
		writeError(w, http.StatusBadRequest, "action must be one of run, pause, or stop")
		return
	}
	targetVUsers := req.TargetVUsers
	if action == "pause" || action == "stop" {
		targetVUsers = 0
	}
	var rampDuration time.Duration
	if strings.TrimSpace(req.RampDuration) != "" {
		var err error
		rampDuration, err = time.ParseDuration(req.RampDuration)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid ramp_duration %q: %v", req.RampDuration, err))
			return
		}
		if rampDuration <= 0 {
			writeError(w, http.StatusBadRequest, "ramp_duration must be positive")
			return
		}
	}

	if err := s.runner.ScaleVUsersWithOptions(id, req.Group, targetVUsers, ScaleVUsersOptions{RampDuration: rampDuration}); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, engine.ErrInitialRampInProgress) || errors.Is(err, errTestLoadNotReady) || errors.Is(err, errDistributedTestActivating) {
			status = http.StatusConflict
		}
		writeControlSlotOrLeaderErrorForTest(w, s.runner, s.testStatusForRoutingError(id), status, err)
		return
	}
	projectID := ""
	name := ""
	if test, ok := s.runner.GetTest(id); ok {
		projectID = test.ProjectID
		name = test.Name
	}
	auditDetails := map[string]any{"name": name, "group": req.Group, "action": action, "target_vusers": targetVUsers}
	if rampDuration > 0 {
		auditDetails["ramp_duration"] = req.RampDuration
	}
	s.recordAuditEvent(r, "test.vusers.scale", "success", "test", id, projectID, auditDetails)

	payload := map[string]any{
		"test_id":       id,
		"group":         req.Group,
		"action":        action,
		"target_vusers": targetVUsers,
		"status":        "scaled",
	}
	if action == "pause" {
		payload["status"] = "paused"
	} else if action == "stop" {
		payload["status"] = "stopped"
	}
	if rampDuration > 0 {
		payload["status"] = "ramping"
		payload["ramp_duration"] = req.RampDuration
	}
	writeJSON(w, http.StatusOK, payload)
}

// OpenAPI-Responses: 400, 409, 503
func (s *Server) handleUpdateGoalTarget(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	id := r.PathValue("id")
	var req struct {
		Group     string  `json:"group"`
		TargetTPS float64 `json:"target_tps"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Group) == "" {
		writeError(w, http.StatusBadRequest, "group name is required")
		return
	}
	if req.TargetTPS <= 0 || math.IsNaN(req.TargetTPS) || math.IsInf(req.TargetTPS, 0) {
		writeError(w, http.StatusBadRequest, "target_tps must be greater than zero")
		return
	}

	update, err := s.runner.UpdateGoalTargetTPS(id, req.Group, req.TargetTPS)
	if err != nil {
		writeControlSlotOrLeaderErrorForTest(w, s.runner, s.testStatusForRoutingError(id), http.StatusBadRequest, err)
		return
	}
	projectID := ""
	name := ""
	if test, ok := s.runner.GetTest(id); ok {
		projectID = test.ProjectID
		name = test.Name
	}
	s.recordAuditEvent(r, "test.goal_target.adjust", "success", "test", id, projectID, map[string]any{
		"name":               name,
		"group":              req.Group,
		"target_tps":         update.TargetTPS,
		"target_average_tps": update.TargetAverageTPS,
	})

	writeJSON(w, http.StatusOK, update)
}

// OpenAPI-Responses: 400, 409, 503
func (s *Server) handleAdjustDuration(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	id := r.PathValue("id")
	var req struct {
		Duration string `json:"duration"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}

	dur, err := time.ParseDuration(req.Duration)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid duration %q: %v", req.Duration, err))
		return
	}
	if dur <= 0 {
		writeError(w, http.StatusBadRequest, "duration must be positive")
		return
	}

	if err := s.runner.AdjustDuration(id, dur); err != nil {
		writeControlSlotOrLeaderErrorForTest(w, s.runner, s.testStatusForRoutingError(id), http.StatusBadRequest, err)
		return
	}
	projectID := ""
	name := ""
	if test, ok := s.runner.GetTest(id); ok {
		projectID = test.ProjectID
		name = test.Name
	}
	s.recordAuditEvent(r, "test.duration.adjust", "success", "test", id, projectID, map[string]any{"name": name, "duration": req.Duration})

	writeJSON(w, http.StatusOK, map[string]any{
		"test_id":      id,
		"new_duration": req.Duration,
		"status":       "adjusted",
	})
}

// OpenAPI-Responses: 400, 409, 503
func (s *Server) handlePreviewRuntimeAdjustment(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	var req RuntimeAdjustmentRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	preview, err := s.runner.PreviewRuntimeAdjustment(id, req)
	if err != nil {
		writeControlSlotOrLeaderErrorForTest(w, s.runner, s.testStatusForRoutingError(id), http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

// OpenAPI-Responses: 400, 409, 503
func (s *Server) handleApplyRuntimeAdjustment(w http.ResponseWriter, r *http.Request) {
	if !s.requireExecutionLeader(w) {
		return
	}
	var req RuntimeAdjustmentRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	before, _ := s.runner.GetTestSummary(id)
	preview, err := s.runner.ApplyRuntimeAdjustment(id, req)
	if err != nil {
		if errors.Is(err, errNotExecutionLeader) {
			writeNotExecutionLeader(w, "", err)
			return
		}
		if errors.Is(err, errPrimaryControllerUnavailable) {
			writeScaleOutUnavailable(w, true, "", 0, err.Error())
			return
		}
		status := http.StatusBadRequest
		slotMismatch := errors.Is(err, errWrongExecutionSlot) || errors.Is(err, errPrimarySlotRequired)
		if preview != nil || strings.TrimSpace(req.ExpectedRevision) != "" || slotMismatch {
			status = http.StatusConflict
		}
		if slotMismatch {
			testStatus := ""
			if before != nil {
				testStatus = before.Status
			} else {
				testStatus = s.testStatusForRoutingError(id)
			}
			if slotMismatchShouldStampHeader(s.runner, testStatus) {
				w.Header().Set(ownerMismatchHeader, "1")
			}
		}
		writeJSON(w, status, map[string]any{"error": err.Error(), "preview": preview})
		return
	}
	test, _ := s.runner.GetTest(r.PathValue("id"))
	projectID, name := "", ""
	if test != nil {
		projectID, name = test.ProjectID, test.Name
	}
	changes := make([]map[string]any, 0, len(req.Groups))
	for _, requested := range req.Groups {
		change := map[string]any{"group": requested.Name, "target_duration": requested.TargetDuration}
		if requested.TargetVUsers != nil {
			change["target_vusers"] = *requested.TargetVUsers
		}
		if requested.TargetTPS != nil {
			change["target_tps"] = *requested.TargetTPS
		}
		if before != nil {
			for _, group := range before.Groups {
				if group.Name == requested.Name {
					change["previous_duration"] = effectiveGroupDuration(group, before.Duration).String()
					change["previous_vusers"] = groupCurrentVUsers(group)
					break
				}
			}
			if goal, ok := before.GoalTargets[requested.Name]; ok {
				change["previous_tps"] = goal.TargetTPS
			}
		}
		changes = append(changes, change)
	}
	s.recordAuditEvent(r, "test.runtime.adjust", "success", "test", r.PathValue("id"), projectID, map[string]any{
		"name": name, "scenario_duration": preview.Impact.ScenarioDuration, "peak_vusers": preview.Impact.PeakVUsers, "changes": changes,
	})
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) handleSystemVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.versionResponse())
}

// healthCheckSnapshot is the runner-derived part of the health payload, stamped
// with the moment it was built from live runner state. Every probe that reads
// live state republishes it, so under a healthy controller the copy is at most
// one probe interval old; during a durable-write stall it is not republished and
// ages with the stall, which is what healthCheckDurableWriteBypassBudget bounds.
type healthCheckSnapshot struct {
	availability CapacityAvailabilitySnapshot
	testCount    int
	publishedAt  time.Time
}

// healthCheckDurableWriteBypassBudget bounds how long the liveness probe may keep
// answering from a cached snapshot instead of live runner state.
//
// It is derived from the run-driver panic backstop's budget deliberately. The
// bypass exists so the kubelet cannot restart the replica before the backstop has
// finished riding out a stalled store, so it must last exactly as long as the
// backstop can wait and no longer. The backstop caps its own tolerance because
// the in-flight gauge is process-wide (runTestPanicRecoveryDurableWriteExtensions
// and the reasoning above it); an uncapped bypass has the mirror-image failure. A
// durable write that never returns - a black-holed connection with no statement
// timeout, which the runner's context-free writes cannot interrupt - pins the
// gauge above zero forever and never releases tr.mu, so every start, stop, list
// and scale is wedged while the probe answers 200 for the life of the process and
// nothing ever restarts it. Past this budget the handler goes back to the live
// read: it blocks, the probe fails, and the container is restarted onto a fresh
// connection, which is what happened before the bypass existed.
func healthCheckDurableWriteBypassBudget() time.Duration {
	return time.Duration(1+runTestPanicRecoveryDurableWriteExtensions) * runTestPanicRecoveryLockTimeout
}

// healthCheckSnapshotWithoutRunnerLock returns the last published snapshot when
// reading live runner state would block behind a durable write.
//
// /api/v1/system/health is the Kubernetes liveness probe in every shipped
// deployment (periodSeconds 20, timeoutSeconds 3, default failureThreshold 3),
// so the kubelet kills the container roughly 43s after this handler starts
// blocking. Both runner reads in the payload take tr.mu, and the runner
// deliberately holds tr.mu across its durable writes, which take no context and
// can stall for minutes during a managed-database failover. Blocking here would
// therefore restart the pod into the same unreachable store long before the
// run-driver panic backstop's (1+8)*30s extension could ride that failover out -
// the exact crash-loop the extension exists to prevent, and the reason its
// budget is written in minutes.
//
// The bypass is deliberately narrow. With no durable write in flight the
// handler still reads live state, so a mutex a panic genuinely orphaned still
// hangs the probe and still gets the replica restarted. Until the first probe
// has published a snapshot there is nothing to serve and the handler blocks as
// before; a controller reaches that point long before it can stall a write.
//
// It is also bounded. A stalled write recovers, but a black-holed one never
// returns: the gauge stays above zero for the life of the process, tr.mu is never
// released, and an unbounded bypass would answer 200 for a permanently wedged
// controller so the kubelet never restarts it. Once the served copy is older than
// healthCheckDurableWriteBypassBudget - the same budget the panic backstop bounds
// its own use of this gauge with - the handler goes back to the live read and the
// replica is restarted as it was before the bypass existed.
func (s *Server) healthCheckSnapshotWithoutRunnerLock() (healthCheckSnapshot, bool) {
	if s == nil || s.runner == nil {
		return healthCheckSnapshot{}, false
	}
	if s.runner.durableWritesInFlight.Load() <= 0 {
		return healthCheckSnapshot{}, false
	}
	cached := s.healthSnapshot.Load()
	if cached == nil {
		return healthCheckSnapshot{}, false
	}
	budget := healthCheckDurableWriteBypassBudget()
	if budget <= 0 || time.Since(cached.publishedAt) > budget {
		return healthCheckSnapshot{}, false
	}
	return *cached, true
}

func (s *Server) handleHealthCheck(w http.ResponseWriter, r *http.Request) {
	snapshot, cached := s.healthCheckSnapshotWithoutRunnerLock()
	if !cached {
		// Liveness must not refresh durable settings or probe remote generators.
		// Both can outlast the kubelet deadline during a dependency outage. The
		// normal settings/inventory cadences keep these local observations fresh.
		// Retain the runner lock (and its bounded durable-write bypass above) so
		// a genuinely wedged runner still fails liveness.
		s.runner.mu.RLock()
		snapshot = healthCheckSnapshot{
			availability: resolveCapacityAvailabilityWithLiveAt(s.runner.settings, s.runner.cachedLiveAvailableGeneratorCount(time.Now()), time.Now()),
			testCount:    len(s.runner.tests),
			// Stamped after the live reads returned, so the age the bypass bounds is
			// the age of the data being served.
			publishedAt: time.Now(),
		}
		s.runner.mu.RUnlock()
		s.healthSnapshot.Store(&snapshot)
	}
	availability := snapshot.availability
	build := buildinfo.Get()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "healthy",
		"version":         build.Version,
		"display_version": build.DisplayVersion,
		"commit":          build.Commit,
		"revision":        build.Revision,
		"environment":     build.Environment,
		"build_time":      build.BuildTime,
		"ws_clients":      s.hub.ClientCount(),
		"test_count":      snapshot.testCount,
		"capacity_availability": map[string]any{
			"source":                          availability.Source,
			"configured_available_generators": availability.ConfiguredAvailableGenerators,
			"effective_available_generators":  availability.EffectiveAvailableGenerators,
			"live_available_generators":       availability.LiveAvailableGenerators,
			"reserved_generators":             availability.ReservedGenerators,
			"shared_available_generators":     availability.SharedAvailableGenerators,
			"warnings":                        availability.Warnings,
		},
	})
}

// OpenAPI-Responses: 200
func (s *Server) handleGetSystemSettings(w http.ResponseWriter, r *http.Request) {
	settings := s.systemSettingsDomainService().Get()
	s.writeSystemSettingsResponseForRequest(r.Context(), w, http.StatusOK, settings)
}

// OpenAPI-Responses: 200, 409, 412, 428
func (s *Server) handleUpdateSystemSettings(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	decoded, err := decodeSystemSettingsUpdate(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if ceilingErr := validateScaleOutMaxSlotsCeiling(s.scaleOutEnabled, s.scaleOutMaxSlots, decoded.Settings.ControllerScaling.MaxSlots); ceilingErr != nil {
		writeError(w, http.StatusBadRequest, ceilingErr.Error())
		return
	}
	ifMatchRevision, err := parseSystemSettingsIfMatch(r.Header.Get("If-Match"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	bodyRevision := strings.TrimSpace(decoded.ExpectedRevision)
	if bodyRevision != "" && !validSystemSettingsRevision(bodyRevision) {
		writeError(w, http.StatusBadRequest, "expected_revision must be the revision returned by GET /api/v1/system/settings")
		return
	}
	if ifMatchRevision != "" && bodyRevision != "" && ifMatchRevision != bodyRevision {
		writeError(w, http.StatusBadRequest, "If-Match and expected_revision must identify the same system-settings revision")
		return
	}
	expectedRevision := ifMatchRevision
	if expectedRevision == "" {
		expectedRevision = bodyRevision
	}
	if expectedRevision == "" {
		writeError(w, http.StatusPreconditionRequired, "system settings update requires If-Match or expected_revision from GET /api/v1/system/settings")
		return
	}
	requiredAuditOperationID := ""
	result, err := s.systemSettingsDomainService().Update(decoded.Settings, body, expectedRevision, func(plan systemSettingsUpdatePlan) error {
		if !plan.PolicyChanged && !plan.NotificationCredentialsChanged {
			return nil
		}
		operationID, auditErr := s.beginRequiredAuditOperation(r, "system.settings.update", "system_settings", "global", "", map[string]any{
			"allow_source_secret_migration":                plan.Candidate.ScriptImports.AllowSourceSecretMigration,
			"allow_retained_credential_transport_edits":    plan.Candidate.ScriptImports.AllowRetainedCredentialTransportEdits,
			"source_secret_migration_policy_changed":       plan.SourceSecretMigrationChanged,
			"retained_credential_transport_policy_changed": plan.RetainedCredentialTransportChanged,
			"notification_credentials_changed":             plan.NotificationCredentialsChanged,
			"notification_credential_count_before":         plan.PreviousCredentialCount,
			"notification_credential_count_after":          plan.CandidateCredentialCount,
		})
		if auditErr != nil {
			return auditErr
		}
		requiredAuditOperationID = operationID
		return nil
	})
	var preCommitErr *systemSettingsBeforeCommitError
	if errors.As(err, &preCommitErr) {
		writeError(w, http.StatusServiceUnavailable, "system settings audit is unavailable; governed settings were not changed")
		return
	}
	if err != nil {
		if requiredAuditOperationID != "" {
			outcome := "update_failed"
			auditDetails := map[string]any{
				"allow_source_secret_migration":                result.Candidate.ScriptImports.AllowSourceSecretMigration,
				"allow_retained_credential_transport_edits":    result.Candidate.ScriptImports.AllowRetainedCredentialTransportEdits,
				"source_secret_migration_policy_changed":       result.SourceSecretMigrationChanged,
				"retained_credential_transport_policy_changed": result.RetainedCredentialTransportChanged,
				"notification_credentials_changed":             result.NotificationCredentialsChanged,
				"notification_credential_count_before":         result.PreviousCredentialCount,
				"notification_credential_count_after":          result.CandidateCredentialCount,
			}
			if errors.Is(err, errSystemSettingsConflict) {
				outcome = "conflict"
			} else if strings.Contains(err.Error(), "persist settings") {
				outcome = "persistence_error"
				auditDetails["commit_state"] = "ambiguous"
			}
			if auditErr := s.completeRequiredAuditOperation(r, requiredAuditOperationID, "system.settings.update", "failed", outcome, "system_settings", "global", "", auditDetails); auditErr != nil {
				writeError(w, http.StatusServiceUnavailable, "system settings audit outcome could not be persisted")
				return
			}
		}
		if errors.Is(err, errSystemSettingsConflict) {
			status := http.StatusConflict
			if ifMatchRevision != "" {
				status = http.StatusPreconditionFailed
			}
			writeError(w, status, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	auditDetails := map[string]any{
		"auth_mode":                                    result.Updated.Auth.Mode,
		"allow_source_secret_migration":                result.Updated.ScriptImports.AllowSourceSecretMigration,
		"allow_retained_credential_transport_edits":    result.Updated.ScriptImports.AllowRetainedCredentialTransportEdits,
		"source_secret_migration_policy_changed":       result.SourceSecretMigrationChanged,
		"retained_credential_transport_policy_changed": result.RetainedCredentialTransportChanged,
		"notification_credentials_changed":             result.NotificationCredentialsChanged,
		"notification_credential_count_before":         result.PreviousCredentialCount,
		"notification_credential_count_after":          result.CandidateCredentialCount,
	}
	if result.MetricSLADefaultsChanged {
		auditDetails["metric_sla_defaults_changed"] = true
		auditDetails["metric_sla_default_count_before"] = len(result.Previous.MetricSLAs.Defaults)
		auditDetails["metric_sla_default_count_after"] = len(result.Updated.MetricSLAs.Defaults)
		auditDetails["metric_sla_default_ids_added"] = result.MetricSLADefaultIDsAdded
		auditDetails["metric_sla_default_ids_changed"] = result.MetricSLADefaultIDsChanged
		auditDetails["metric_sla_default_ids_removed"] = result.MetricSLADefaultIDsRemoved
		auditDetails["metric_sla_defaults_reordered"] = result.MetricSLADefaultsReordered
	}
	if requiredAuditOperationID != "" {
		if auditErr := s.completeRequiredAuditOperation(r, requiredAuditOperationID, "system.settings.update", "success", "updated", "system_settings", "global", "", auditDetails); auditErr != nil {
			writeError(w, http.StatusServiceUnavailable, "system settings were updated but the governed-change audit outcome could not be persisted; reload settings before retrying")
			return
		}
	} else {
		s.recordAuditEvent(r, "system.settings.update", "success", "system_settings", "global", "", auditDetails)
	}

	if s.scaleOutEnabled && s.leadership != nil {
		s.leadership.setMaxSlots(s.maxTrackedScaleOutSlots())
	}

	s.writeSystemSettingsResponseForRequest(r.Context(), w, http.StatusOK, result.Updated)
}

func (s *Server) requestCanReadUnredactedWebhookURLs(ctx context.Context, settings SystemSettings) bool {
	user, hasUser := AuthenticatedUserFromContext(ctx)
	sa, hasSA := AuthenticatedServiceAccountFromContext(ctx)
	effectiveAuth := normalizeAuthSettings(settings.Auth)
	if s != nil {
		effectiveAuth = s.authSettingsForRuntime(settings.Auth)
	}
	if !hasUser && !hasSA {
		return !productionMode() && isAuthBypassMode(effectiveAuth.Mode)
	}
	return hasUser && user != nil && user.hasGlobalRole(RoleSystemAdmin) && serviceAccountAllowsScopes(sa, []string{"settings:manage"})
}

func redactNotificationWebhookURLsInResponse(response map[string]any) {
	notifications, _ := response["notifications"].(map[string]any)
	webhooks, _ := notifications["webhooks"].([]any)
	for _, item := range webhooks {
		webhook, ok := item.(map[string]any)
		if !ok {
			continue
		}
		rawURL, _ := webhook["url"].(string)
		if strings.TrimSpace(rawURL) != "" {
			webhook["url"] = redactURL(rawURL)
			webhook[redactedWebhookURLField] = true
		}
	}
}

func (s *Server) writeSystemSettingsResponseForRequest(ctx context.Context, w http.ResponseWriter, status int, settings SystemSettings) {
	revision := systemSettingsRevision(settings)
	w.Header().Set("ETag", systemSettingsETag(revision))
	w.Header().Set("Cache-Control", "no-store")
	response := redactedSystemSettingsResponse(settings)
	canReadSecretsMeta := s.requestCanReadUnredactedWebhookURLs(ctx, settings)
	if !canReadSecretsMeta {
		redactNotificationWebhookURLsInResponse(response)
		redactConfluenceSettingsInResponse(response)
	}
	if aiAgent, ok := response["ai_agent"].(map[string]any); ok {
		normalizedAgent := normalizeAIAgentSettings(settings.AIAgent)
		aiAgent["has_stored_api_key"] = s.hasActiveAIAgentStoredKey(ctx, normalizedAgent)
		aiAgent["has_env_api_key"] = normalizedAgent.hasEnvAPIKey()
		aiAgent["key_storage_available"] = s.aiAgentKeyStorageAvailable()
	}
	if adminSupport, ok := response["admin_support"].(map[string]any); ok {
		normalizedSupport := normalizeAdminSupportSettings(settings.AdminSupport)
		proj := s.projectAdminSupportCredentialStatus(ctx, normalizedSupport)
		adminSupport["active_source"] = proj.ActiveWebhookSource
		adminSupport["has_stored_webhook_url"] = proj.HasStoredWebhookURL
		adminSupport["has_env_webhook_url"] = proj.HasEnvWebhookURL
		adminSupport["webhook_host"] = proj.WebhookHost
		adminSupport["client_secret_source"] = proj.ActiveClientSecretSource
		adminSupport["has_stored_client_secret"] = proj.HasStoredClientSecret
		adminSupport["has_env_client_secret"] = proj.HasEnvClientSecret
		adminSupport["workload_identity_available"] = proj.WorkloadIdentityAvailable
		adminSupport["key_storage_available"] = proj.KeyStorageAvailable
		if !canReadSecretsMeta {
			redactAdminSupportSettingsInResponse(response)
		}
	}
	response["revision"] = revision
	writeJSON(w, status, response)
}

func writeSystemSettingsResponse(w http.ResponseWriter, status int, settings SystemSettings) {
	revision := systemSettingsRevision(settings)
	w.Header().Set("ETag", systemSettingsETag(revision))
	w.Header().Set("Cache-Control", "no-store")
	response := redactedSystemSettingsResponse(settings)
	redactNotificationWebhookURLsInResponse(response)
	redactConfluenceSettingsInResponse(response)
	redactAdminSupportSettingsInResponse(response)
	response["revision"] = revision
	writeJSON(w, status, response)
}

func (s *Server) prepareScopedWSAuth(w http.ResponseWriter, r *http.Request, projectID string) (func(context.Context, string, bool, bool) bool, bool) {
	authorizeDetailed, ok := s.prepareScopedWSAuthDetailed(w, r, projectID)
	if !ok {
		return nil, false
	}
	return func(ctx context.Context, proj string, requireEditor, bounded bool) bool {
		allowed, _ := authorizeDetailed(ctx, proj, requireEditor, bounded)
		return allowed
	}, true
}

func (s *Server) prepareScopedWSAuthDetailed(w http.ResponseWriter, r *http.Request, projectID string) (func(context.Context, string, bool, bool) (bool, bool), bool) {
	ctx, cancel := context.WithTimeout(r.Context(), defaultCacheWriteTimeout)
	defer cancel()
	release, err := s.acquireDebugWSAuth(ctx)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "websocket authorization unavailable")
		return nil, false
	}
	bounded := s.websocketSupportsBoundedAuth()
	var authorize func(context.Context, string, bool, bool) (bool, bool)
	if bounded {
		authorize = s.websocketBoundedScopedAuthorizerDetailed(r.WithContext(ctx))
	} else {
		// Legacy stores cannot cancel their initial identity snapshot. At most
		// maxConcurrentDebugWSAuthChecks goroutines may be stuck here; each keeps
		// its slot until it finishes, even if the request has already timed out.
		result := make(chan func(context.Context, string, bool, bool) (bool, bool), 1)
		go func() {
			defer release()
			result <- s.websocketBoundedScopedAuthorizerDetailed(r.WithContext(ctx))
		}()
		select {
		case authorize = <-result:
		case <-ctx.Done():
			writeError(w, http.StatusServiceUnavailable, "websocket authorization unavailable")
			return nil, false
		}
	}
	// Refuse the upgrade if the provider or project grant changed since the
	// middleware admitted it. A live settings change can occur between them.
	allowed := !bounded
	if bounded {
		allowed, _ = authorize(ctx, projectID, false, true)
		release()
	}
	if ctx.Err() != nil {
		writeError(w, http.StatusServiceUnavailable, "websocket authorization unavailable")
		return nil, false
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "websocket authorization changed")
		return nil, false
	}
	return authorize, true
}

func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	authorize, ok := s.prepareScopedWSAuthDetailed(w, r, projectID)
	if !ok {
		return
	}
	fanoutBacked := s.scaleOutEnabled || (s.haExecution && !s.runner.holdsExecutionLeadership())
	if s.scaleOutEnabled {
		// SO-17: with scale-out the shared /ws is served by whichever
		// controller the client reached, and every controller has its own
		// events to deliver. A fan-out outage degrades it to this
		// controller's events (remote events resume when fan-out does)
		// instead of refusing it or closing it: reconnecting elsewhere would
		// not restore the missing events.
		fanoutBacked = false
	}
	if fanoutBacked && s.remoteFanoutConfigured() && !s.fanoutSubscribed.Load() {
		w.Header().Set("Retry-After", "2")
		writeError(w, http.StatusServiceUnavailable, "live event fan-out is temporarily unavailable")
		return
	}
	var debugAuthorized func(context.Context, string) bool
	if !s.scaleOutEnabled {
		legacyAuthorize := func(ctx context.Context, proj string, requireEditor, bounded bool) bool {
			allowed, _ := authorize(ctx, proj, requireEditor, bounded)
			return allowed
		}
		debugAuthorized = func(parent context.Context, eventProjectID string) bool {
			return s.debugWSMayDeliver(parent, eventProjectID, legacyAuthorize)
		}
	}
	s.hub.serveProjectWSWithFanoutDetailedAuth(w, r, projectID, fanoutBacked, func() (bool, bool) { return authorize(context.Background(), projectID, false, false) }, debugAuthorized, s.websocketDeliveryAuthorizerDetailed(r, projectID, authorize))
}

func (s *Server) handleTestStream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	test, ok := s.runner.GetTest(id)
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}
	projectID := normalizeProjectID(test.ProjectID)
	authorize, ok := s.prepareScopedWSAuthDetailed(w, r, projectID)
	if !ok {
		return
	}
	fanoutBacked := (s.scaleOutEnabled && (!s.runner.holdsExecutionLeadership() || managedTestEffectiveOwnerSlot(test) != s.runner.runnerExecutionSlot())) ||
		(s.haExecution && !s.runner.holdsExecutionLeadership())
	if fanoutBacked && s.remoteFanoutConfigured() && !s.fanoutSubscribed.Load() {
		w.Header().Set("Retry-After", "2")
		writeError(w, http.StatusServiceUnavailable, "live event fan-out is temporarily unavailable")
		return
	}
	var fanoutNeeded func() bool
	if s.scaleOutEnabled {
		testID := test.ID
		fanoutNeeded = func() bool {
			return s.runner.testStreamRequiresFanout(testID)
		}
	}
	s.hub.serveTestWSWithDynamicFanoutDetailedAuth(w, r, test.ID, projectID, fanoutBacked, fanoutNeeded, func() (bool, bool) {
		return authorize(context.Background(), projectID, false, false)
	}, s.websocketDeliveryAuthorizerDetailed(r, projectID, authorize))
}

var validateScript = importreview.ValidateScript

type scriptValidationResponse = importreview.ScriptValidationResponse

func buildScriptValidationResponse(scriptID string, script *dsl.Script, resolvers ...engine.SecretResolver) scriptValidationResponse {
	return importreview.BuildScriptValidationResponse(scriptID, script, resolvers...)
}

var buildScriptValidationResponseWithVariables = importreview.BuildScriptValidationResponseWithVariables

func buildDraftScriptValidationResponseWithVariables(scriptID string, script *dsl.Script, variables map[string]string, resolvers ...engine.SecretResolver) scriptValidationResponse {
	return importreview.BuildDraftScriptValidationResponseWithVariables(scriptID, script, variables, resolvers...)
}

var buildScriptValidationResponseFromIssues = importreview.BuildScriptValidationResponseFromIssues

var scriptHasAuthoringProvenance = importreview.ScriptHasAuthoringProvenance

var validationWarnings = importreview.ValidationWarnings

var needsRecordedResourceMetadataWarning = importreview.NeedsRecordedResourceMetadataWarning

var hasRecordedResourceMetadata = importreview.HasRecordedResourceMetadata

var recordedResourceMetadataWarning = importreview.RecordedResourceMetadataWarning

var buildValidationRuntimeSettingsParity = importreview.BuildValidationRuntimeSettingsParity

var validationMustPreserveImportedRuntimeFinding = importreview.ValidationMustPreserveImportedRuntimeFinding

var validationRuntimeSettingMigrationPolicy = importreview.ValidationRuntimeSettingMigrationPolicy

var validationImportPreservedValue = importreview.ValidationImportPreservedValue

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// decodeJSONBody decodes the JSON request body into dst. On failure it writes a
// 400 "invalid request body" response and returns false, signalling the caller
// to stop (the response has already been written). On success it returns true.
// It does not buffer the body — use decodeRequestBody when the body must be read
// again after decoding (e.g. for project-scope resolution).
func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds the configured size limit")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return false
	}
	return true
}

// queryFormat returns the normalized (trimmed, lower-cased) "format" query
// parameter — the conventional selector for response encodings (e.g. "csv",
// "json"). It mirrors the strings.ToLower(strings.TrimSpace(...)) idiom that was
// repeated across the export handlers.
func queryFormat(r *http.Request) string {
	return strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
}

// wantsCSV reports whether the request asked for a CSV-encoded response via
// ?format=csv (case-insensitive, whitespace-tolerant).
func wantsCSV(r *http.Request) bool {
	return queryFormat(r) == "csv"
}

var (
	clientErrorStepLabelPattern = regexp.MustCompile(`(?:\b(?:init|actions|teardown)\[\d+\]|\.(?:control\.(?:steps|else|default|(?:cases|branches)\[\d+\]\.steps)\[\d+\]|params\.requests\[\d+\]))(?:\.(?:control\.(?:steps|else|default|(?:cases|branches)\[\d+\]\.steps)\[\d+\]|params\.requests\[\d+\]))*\s+"(?:\\.|[^"\\])*"`)
	clientErrorBareTokenPattern = regexp.MustCompile(`\b[A-Za-z0-9+/=_-]{24,}\b`)
)

func isMultiUnderscoreActionIdentifier(token string) bool {
	if strings.Count(token, "_") < 2 {
		return false
	}
	for i := 0; i < len(token); i++ {
		ch := token[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '-' {
			continue
		}
		return false
	}
	lower := strings.ToLower(token)
	for _, prefix := range []string{
		"sk_live_", "sk_test_", "pk_live_", "pk_test_", "rk_live_", "rk_test_",
		"whsec_", "github_pat_", "ghp_", "gho_", "ghu_", "ghs_", "ghr_",
		"glpat_", "xoxb_", "xoxp_", "xoxa_", "xoxr_", "xoxs_",
	} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	return true
}

func scrubClientErrorMessage(msg string) string {
	if !clientErrorStepLabelPattern.MatchString(msg) {
		return scrub.Value(msg, scrub.Policy{})
	}
	prefix := "apex~stepid~"
	for strings.Contains(msg, prefix) {
		prefix += "~"
	}
	var protected []string
	protectedMsg := clientErrorStepLabelPattern.ReplaceAllStringFunc(msg, func(segment string) string {
		quoteStart := strings.IndexByte(segment, '"')
		if quoteStart < 0 || len(segment) < quoteStart+2 || segment[len(segment)-1] != '"' {
			return segment
		}
		coordPrefix := segment[:quoteStart]
		inner := segment[quoteStart+1 : len(segment)-1]
		labelScrubbed := scrub.ValueLabel(inner, scrub.Policy{})
		matches := clientErrorBareTokenPattern.FindAllStringIndex(labelScrubbed, -1)
		if len(matches) == 0 {
			return coordPrefix + `"` + labelScrubbed + `"`
		}
		var out strings.Builder
		last := 0
		for _, m := range matches {
			start, end := m[0], m[1]
			out.WriteString(labelScrubbed[last:start])
			token := labelScrubbed[start:end]
			adjacentDot := (start > 0 && labelScrubbed[start-1] == '.') || (end < len(labelScrubbed) && labelScrubbed[end] == '.')
			if !adjacentDot && isMultiUnderscoreActionIdentifier(token) {
				placeholder := prefix + strconv.Itoa(len(protected)) + "~"
				protected = append(protected, token)
				out.WriteString(placeholder)
			} else {
				out.WriteString(token)
			}
			last = end
		}
		out.WriteString(labelScrubbed[last:])
		return coordPrefix + `"` + out.String() + `"`
	})
	scrubbed := scrub.Value(protectedMsg, scrub.Policy{})
	for i, token := range protected {
		placeholder := prefix + strconv.Itoa(i) + "~"
		scrubbed = strings.ReplaceAll(scrubbed, placeholder, token)
	}
	return scrubbed
}

func writeError(w http.ResponseWriter, status int, msg string) {
	// Never leak internal error detail (DB errors, file paths, stack context) to
	// clients on 5xx responses. Log a credential-scrubbed detail under a
	// correlation ID and return a generic message referencing that ID. Inside
	// the access logger the ID is the request ID, so the reported ref also
	// finds the request's access line.
	//
	// A store error from a project_id constraint (storage.ErrProjectIDRequired,
	// WP4.1) is the caller's missing project, not a server fault: answer 400
	// with the sentinel's text and none of the driver detail.
	if status >= http.StatusInternalServerError && strings.Contains(msg, storage.ErrProjectIDRequired.Error()) {
		slog.Warn("store refused a write without a project", "detail", scrub.Value(msg, scrub.Policy{}))
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": storage.ErrProjectIDRequired.Error()})
		return
	}
	// A foreign-key refusal (storage.ErrReferenceConflict, WP4.5). The rule:
	// a handler that answers it as a client error (4xx) is passing on a
	// store refusal caused by the request, which named a record that is
	// gone or removes one still in use: answer 409 with the sentinel's text
	// and none of the driver detail. A handler that answers 5xx reached it
	// on an internal path no request input decides; that stays a 500, whose
	// detail (the driver's constraint text) is logged below under the ref.
	if status >= http.StatusBadRequest && status < http.StatusInternalServerError && strings.Contains(msg, storage.ErrReferenceConflict.Error()) {
		slog.Warn("store refused a write on a reference", "status", status, "detail", scrub.Value(msg, scrub.Policy{}))
		writeJSON(w, http.StatusConflict, map[string]string{"error": storage.ErrReferenceConflict.Error()})
		return
	}
	if status >= http.StatusInternalServerError {
		writeJSON(w, status, map[string]string{
			"error": "internal server error",
			"ref":   logServerErrorDetail(w, status, msg),
		})
		return
	}
	writeJSON(w, status, map[string]string{"error": scrubClientErrorMessage(msg)})
}

// logServerError records the internal cause of a 5xx answered with a
// structured body rather than writeError's generic envelope, under the same
// message and ref writeError uses, and returns the ref for the body. The cause
// is credential-scrubbed and never sent to the client.
func logServerError(w http.ResponseWriter, status int, cause error, attrs ...any) string {
	detail := ""
	if cause != nil {
		detail = cause.Error()
	}
	return logServerErrorDetail(w, status, detail, attrs...)
}

// logServerErrorDetail is the one writer of "internal server error" lines,
// shared by writeError and logServerError so both stay searchable alike.
func logServerErrorDetail(w http.ResponseWriter, status int, detail string, attrs ...any) string {
	ref := errorReferenceFor(w)
	args := append([]any{"ref", ref, "status", status}, attrs...)
	if detail != "" {
		args = append(args, "detail", scrub.Value(detail, scrub.Policy{}))
	}
	slog.Error("internal server error", args...)
	return ref
}

// newErrorReference returns a short opaque ID correlating a client-visible 5xx
// response with the detailed server-side log entry.
func newErrorReference() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "unknown"
	}
	return hex.EncodeToString(buf[:])
}

type SLABreachReport = runcontract.SLABreachReport

// MetricSLAProvisional is the provisional-evaluation block of an active
// run's SLA status.
type MetricSLAProvisional = runcontract.MetricSLAProvisional

func (s *Server) handleGetTestSLAStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	// First check memory
	test, ok := s.runner.GetTest(id)
	if ok {
		if isTerminalTestStatus(test.Status) {
			// A finished run is answered from its archive; drop any
			// provisional evaluation held for it.
			s.runner.metricSLALive().evict(test.ID)
			manifest, err := s.runner.GetRunArchiveManifest(id)
			if err == nil {
				s.writeArchivedSLAReport(w, id, manifest)
				return
			}
			if criteria := terminalSLACriteriaForTest(test); criteria.any() && s.answerTerminalSLAStatusWithoutManifest(w, id, test, criteria) {
				return
			}
		}
		metricSLAs, frozen := metricSLAStatusForTest(test, s.runner.GetSystemSettingsDurable())
		var metricResults []analysis.MetricSLAResult
		var provisional *runcontract.MetricSLAProvisional
		if frozen && !isTerminalTestStatus(test.Status) {
			// An active run: judge the frozen set on the evidence so far.
			// Display only; the archive's results are the verdict.
			if results, state, ok := s.runner.provisionalMetricSLAs(r.Context(), test, metricSLAs); ok {
				metricResults, provisional = results, state
			}
		}
		s.writeSLAReport(w, id, test.Status, test.GoalConfig, test.LiveMetrics, metricSLAs, frozen, metricResults, provisional)
		return
	}

	// Then check archive
	_, ok = s.runner.GetRunArchive(id)
	if !ok {
		writeError(w, http.StatusNotFound, "test not found")
		return
	}

	// Determine SLA status from the archive record if available
	manifest, err := s.runner.GetRunArchiveManifest(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to load archive manifest for SLA: "+err.Error())
		return
	}

	s.writeArchivedSLAReport(w, id, manifest)
}

// answerTerminalSLAStatusWithoutManifest answers for a finished run whose
// archive manifest could not be read yet, from the archive's state: the
// manifest after all, "pending" (503), an error, or "incomplete". It reports
// false when the live view should answer instead, which is only ever the case
// for criteria that cannot fail the run (warning-only rules, or metric SLAs
// of a run that did not complete).
func (s *Server) answerTerminalSLAStatusWithoutManifest(w http.ResponseWriter, id string, test *ManagedTest, criteria terminalSLACriteria) bool {
	now := time.Now()
	// Metric SLAs that cannot fail the run, with no transaction criteria
	// beside them, take the bounded advisory path. (Warning-only transaction
	// rules keep the path below, as before metric SLAs existed.)
	if !criteria.canFail() && !criteria.transaction {
		return s.answerAdvisorySLAStatusWithoutManifest(w, id, test, criteria, now)
	}
	// The run has criteria its archive judges: a live report would show
	// them unjudged as passing, so answer from the archive's state instead.
	recovering := runArchiveRecoveryLive(test.ArchiveRecovery, now)
	jobPending, jobErr := s.runner.archiveFinalizationJobPending(test.ID)
	if jobErr == nil {
		jobErr = s.runner.archiveStateLookupError(test.ID)
	}
	if jobErr != nil {
		writeError(w, http.StatusInternalServerError, "the run's archive state could not be read")
		return true
	}
	// A finalization job (prepared or not) will still publish the archive,
	// but jobs retry without limit: past the longest legitimate finalization
	// (collection recovery plus one attempt) a job that never succeeds is
	// stuck, not pending.
	recovering = recovering || jobPending && slaFinalizationStillExpected(test, now)
	if definitiveRunArchiveFailure(test.ArchiveFailure) && !recovering {
		// Finalization gave up: the outcome will never arrive. (The routine
		// "unconfirmed" marker, written with every terminal status until the
		// archive job exists, is not.)
		writeError(w, http.StatusInternalServerError, "the run's archive could not be finalized, so its SLA outcome is unavailable")
		return true
	}
	absent, lookupErr := s.runArchiveAbsent(test.ID)
	if lookupErr == nil && !absent {
		// The record exists: the in-memory attach may simply lag the catalog
		// commit, so read once more.
		if manifest, err := s.runner.GetRunArchiveManifest(test.ID); err == nil {
			s.writeArchivedSLAReport(w, id, manifest)
			return true
		}
	}
	pending := recovering || slaStatusPending(test, now)
	if lookupErr != nil || !absent && !pending {
		// The archive's existence could not be checked, or it exists and
		// stayed unreadable: an error, never "pending" or "incomplete".
		writeError(w, http.StatusInternalServerError, "the run's archive could not be read")
		return true
	}
	if pending {
		writeSLAStatusPending(w, criteria.label())
		return true
	}
	if !criteria.canFail() {
		return false
	}
	// Long finished with no archive (pruned by retention, or never
	// published): the archived outcome is unknown.
	report := SLABreachReport{TestID: id, Status: test.Status, SLAIncomplete: true,
		Details: []string{"the run's archive is not available, so its SLA outcome is unknown"}}
	if criteria.metricSLAsFrozen {
		report.MetricSLAs, report.MetricSLAsFrozen = criteria.metricSLAs, true
	}
	writeJSON(w, http.StatusOK, report)
	return true
}

// Advisory criteria cannot change a run's outcome, so their wait is always
// bounded: slaStatusAdvisoryWait while an archive is on its way (kept below
// the time apexctl waits on a pending status by default; a caller with a
// shorter --timeout of its own can still time out while results are pending),
// and slaStatusAdvisoryGrace right after a run that reached its load phase
// ends, before its finalization job exists.
const (
	slaStatusAdvisoryWait  = 30 * time.Minute
	slaStatusAdvisoryGrace = 2 * time.Minute
)

// answerAdvisorySLAStatusWithoutManifest answers for criteria that cannot
// fail the run. Their results are worth a bounded wait while an archive is
// actually coming; anything else (no archive expected, a lost or unreadable
// archive, a storage error, a wait that ran out) leaves the answer to the
// live view. It never answers with an error or an incomplete SLA.
func (s *Server) answerAdvisorySLAStatusWithoutManifest(w http.ResponseWriter, id string, test *ManagedTest, criteria terminalSLACriteria, now time.Time) bool {
	jobPending, jobErr := s.runner.archiveFinalizationJobPending(test.ID)
	if jobErr != nil || s.runner.archiveStateLookupError(test.ID) != nil {
		return false
	}
	absent, lookupErr := s.runArchiveAbsent(test.ID)
	if lookupErr != nil {
		return false
	}
	if !absent {
		if manifest, err := s.runner.GetRunArchiveManifest(test.ID); err == nil {
			s.writeArchivedSLAReport(w, id, manifest)
			return true
		}
	}
	if test.EndedAt == nil {
		return false
	}
	sinceEnd := now.Sub(*test.EndedAt)
	working := jobPending || runArchiveRecoveryLive(test.ArchiveRecovery, now)
	gaveUp := definitiveRunArchiveFailure(test.ArchiveFailure) && !working
	coming := !gaveUp && (working || !absent)
	if coming && sinceEnd < slaStatusAdvisoryWait || !gaveUp && test.StartedAt != nil && sinceEnd < slaStatusAdvisoryGrace {
		writeSLAStatusPending(w, criteria.label())
		return true
	}
	return false
}

// terminalSLACriteria are a finished run's criteria that only its archive
// judges.
type terminalSLACriteria struct {
	transaction, transactionFail bool
	// metric: the run froze metric SLAs, so its results exist only in the
	// archive; metricFail: some of them can fail the run or leave it
	// incomplete.
	metric, metricFail bool
	monitor            bool
	metricSLAs         []analysis.ResolvedMetricSLA
	metricSLAsFrozen   bool
}

func (c terminalSLACriteria) any() bool {
	return c.transaction || c.metric || c.monitor
}

// canFail reports criteria that can fail or make the run incomplete; a
// warning-only set never fails a run.
func (c terminalSLACriteria) canFail() bool {
	return c.transactionFail || c.metricFail || c.monitor
}

func (c terminalSLACriteria) label() string {
	switch {
	case c.transaction:
		return "transaction SLA"
	case c.metric:
		return "metric SLA"
	}
	return "monitoring SLA"
}

func terminalSLACriteriaForTest(test *ManagedTest) terminalSLACriteria {
	var c terminalSLACriteria
	if test.GoalConfig != nil {
		for _, rule := range test.GoalConfig.TransactionRules {
			c.transaction = true
			c.transactionFail = c.transactionFail || rule.Severity != "warning"
		}
	}
	if managedTestHasTransactionResponseTimeSLA(test) {
		c.transaction, c.transactionFail = true, true
	}
	complete := strings.EqualFold(test.Status, "COMPLETE")
	// Frozen metric SLAs are judged from the archive whatever the run's
	// final status and severity, so until the manifest exists their results
	// are pending. Only fail-severity ones on a completed run (like
	// monitoring criteria and required monitors) can change its outcome.
	c.metricSLAs, c.metricSLAsFrozen = metricSLAStatusForTest(test, SystemSettings{})
	c.metric = c.metricSLAsFrozen && len(c.metricSLAs) > 0
	c.metricFail = complete && c.metric && hasFailSeverityMetricSLA(c.metricSLAs)
	if complete && test.GoalConfig != nil {
		for _, rule := range test.GoalConfig.MonitorRules {
			c.monitor = c.monitor || rule.Severity != "warning"
		}
	}
	if complete && test.MonitorBindings != nil {
		for _, binding := range test.MonitorBindings.Sources {
			c.monitor = c.monitor || binding.Required
		}
	}
	return c
}

// slaStatusPendingCode marks a finished run whose SLA outcome is still being
// judged. It is a machine-readable field because 5xx error text is scrubbed.
const slaStatusPendingCode = "sla_status_pending"

// writeSLAStatusPending answers 503 with Retry-After and the pending code.
// It bypasses writeError, which replaces every 5xx body with a generic
// message; the access log records the code at INFO (accessLogLevel), since
// pending is expected, not a server fault.
func writeSLAStatusPending(w http.ResponseWriter, label string) {
	w.Header().Set("Retry-After", "5")
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "terminal " + label + " evidence is not yet available", "code": slaStatusPendingCode})
}

// slaFinalizationStillExpected bounds how long after a run ends an archive
// job is still expected to publish it.
func slaFinalizationStillExpected(test *ManagedTest, now time.Time) bool {
	return test.EndedAt == nil || now.Sub(*test.EndedAt) < archiveCollectionTerminalDeadline+archiveFinalizationAttemptTimeout
}

// runArchiveRecoveryLive reports a collection or publication that is still
// being retried: its archive can still arrive, whatever failure was recorded
// for an earlier attempt and however long ago the run ended.
func runArchiveRecoveryLive(recovery *RunArchiveRecovery, now time.Time) bool {
	if recovery == nil {
		return false
	}
	// Liveness is read from stored state; past the retry window (plus one
	// finalization attempt) no worker is still expected to finish it.
	if recovery.RetryWindowEndsAt != nil && now.After(recovery.RetryWindowEndsAt.Add(archiveFinalizationAttemptTimeout)) {
		return false
	}
	switch recovery.State {
	case "collection_pending", "cache_recovery_pending", "publication_pending":
		return true
	}
	return false
}

func definitiveRunArchiveFailure(failure *storage.RunArchiveFailure) bool {
	if failure == nil {
		return false
	}
	switch failure.Reason {
	case storage.RunArchiveFailureLocalFinalization, storage.RunArchiveFailureRemoteCollection, storage.RunArchiveFailureRemoteUnavailable:
		return true
	}
	return false
}

// runArchiveAbsent reports whether the run has no archive record at all;
// a failed lookup is an error, never "absent".
func (s *Server) runArchiveAbsent(id string) (bool, error) {
	if s.store == nil {
		_, known := s.runner.GetRunArchive(id)
		return !known, nil
	}
	record, err := s.store.GetRunArchive(id)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return record == nil, nil
}

// slaStatusPendingWindow is how long after a run ends its archive may still
// be finalizing: twice the controller's finalization attempt. Past it, a
// missing archive is not "pending" any more.
const slaStatusPendingWindow = 2 * archiveFinalizationAttemptTimeout

func slaStatusPending(test *ManagedTest, now time.Time) bool {
	return test.EndedAt == nil || now.Sub(*test.EndedAt) < slaStatusPendingWindow
}

func (s *Server) writeArchivedSLAReport(w http.ResponseWriter, id string, manifest *RunArchiveManifest) {
	status := "COMPLETE"
	if manifest != nil && strings.TrimSpace(manifest.Status) != "" {
		status = manifest.Status
	}
	report := SLABreachReport{
		TestID:                            id,
		Status:                            status,
		SLAEvaluated:                      manifest.SLAEvaluated,
		SLABreached:                       manifest.SLABreached,
		Details:                           manifest.SLADetails,
		TransactionRuleResults:            manifest.TransactionRuleResults,
		TransactionResponseTimeSLAResults: append([]TransactionResponseTimeSLAResult(nil), manifest.TransactionResponseTimeSLAResults...),
		MetricSLAResults:                  reportMetricSLAResults(manifest),
		// Report and CI treat incomplete acceptance evidence as Inconclusive;
		// clients see the same signal here.
		SLAIncomplete: monitoringAcceptanceIncomplete(manifest),
		DeviceNotes:   manifest.DeviceKindNotes,
	}
	if freeze := metricSLAsFromManifest(manifest); freeze != nil {
		report.MetricSLAs, report.MetricSLAsFrozen = analysis.CloneResolvedMetricSLAs(freeze.SLAs), true
	} else if manifest.InitialProvenance != nil {
		// Admitted before metric SLAs existed: final, with none (as the
		// in-memory answer reports it).
		report.MetricSLAsFrozen = true
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) writeSLAReport(w http.ResponseWriter, id, status string, cfg *GoalConfig, live *LiveMetrics, metricSLAs []analysis.ResolvedMetricSLA, metricSLAsFrozen bool, metricResults []analysis.MetricSLAResult, provisional *runcontract.MetricSLAProvisional) {
	if live == nil {
		writeJSON(w, http.StatusOK, SLABreachReport{
			TestID:               id,
			Status:               status,
			SLABreached:          false,
			MetricSLAs:           metricSLAs,
			MetricSLAsFrozen:     metricSLAsFrozen,
			MetricSLAResults:     metricResults,
			MetricSLAProvisional: provisional,
		})
		return
	}

	breach := live.GoalStatus != nil && live.GoalStatus.BreachActive
	var details []string
	if live.GoalStatus != nil && live.GoalStatus.LatencyBreached {
		details = append(details, goalLatencyBreachDetail)
	}
	if live.GoalStatus != nil && live.GoalStatus.ErrorBreached {
		details = append(details, goalErrorRateBreachDetail)
	}
	if live.GoalStatus != nil && live.GoalStatus.ErrorCountBreached {
		details = append(details, "Total error count breached threshold")
	}
	if live.GoalStatus != nil && live.GoalStatus.ServerProcessingBreached {
		details = append(details, "Server processing time breached threshold")
	}
	if live.GoalStatus != nil && live.GoalStatus.TransferBreached {
		details = append(details, "Transfer time breached threshold")
	}

	evaluated := hasLiveGoalConfig(cfg)
	if goalConfigOnlyHasTransactionResponseTimeSLA(cfg) {
		evaluated = false
	}
	writeJSON(w, http.StatusOK, SLABreachReport{
		TestID:                            id,
		Status:                            status,
		SLAEvaluated:                      evaluated,
		SLABreached:                       breach,
		Details:                           details,
		TransactionResponseTimeSLAResults: append([]TransactionResponseTimeSLAResult(nil), live.TransactionResponseTimeSLA...),
		MetricSLAs:                        metricSLAs,
		MetricSLAsFrozen:                  metricSLAsFrozen,
		MetricSLAResults:                  metricResults,
		MetricSLAProvisional:              provisional,
	})
}

func managedTestHasTransactionResponseTimeSLA(test *ManagedTest) bool {
	if test == nil {
		return false
	}
	if test.GoalConfig != nil && test.GoalConfig.TransactionResponseTimeSLAMs != nil {
		return true
	}
	for _, group := range test.Groups {
		if group.TransactionResponseTimeSLAMs != nil {
			return true
		}
		policy := group.ResolvedTransactionSLA
		if policy == nil || !policy.HasJudgedTarget() {
			continue
		}
		if policy.HasCriterionBeforeJudging() {
			return true
		}
		// The Appium built-in alone: whether it judged anything is known
		// only from the archive (live rows and per-window counts do not
		// survive every reload), so a finished run waits on the archive,
		// which answers "no criteria" when it judged nothing. Not a run
		// that never started (no archive comes), nor a script that cannot
		// emit a transaction the built-in judges (only its iteration). A
		// group whose shipped script is no longer held, and was not
		// recorded as unable to, waits.
		if test.StartedAt == nil {
			continue
		}
		if !groupCannotEmitDeviceTransitionTransaction(group) {
			return true
		}
	}
	return false
}

// appiumScriptEmitsNoDeviceTransitions reports an Appium script that emits
// no transaction the built-in transition SLA judges (only its iteration):
// TestGroup.NoDeviceTransitionTransactions, which other protocols leave unset.
func appiumScriptEmitsNoDeviceTransitions(script *dsl.Script) bool {
	return script != nil && strings.EqualFold(strings.TrimSpace(script.Protocol), "appium") && !dsl.ScriptCanEmitDeviceTransitionTransaction(script)
}

func groupCannotEmitDeviceTransitionTransaction(group TestGroup) bool {
	if group.script != nil {
		return appiumScriptEmitsNoDeviceTransitions(group.script)
	}
	return group.NoDeviceTransitionTransactions
}

func goalConfigOnlyHasTransactionResponseTimeSLA(config *GoalConfig) bool {
	if config == nil || config.TransactionResponseTimeSLAMs == nil {
		return false
	}
	copy := cloneGoalConfig(config)
	copy.TransactionResponseTimeSLAMs = nil
	return !hasLiveGoalConfig(copy)
}
