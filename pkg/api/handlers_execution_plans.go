package api

// Execution plans: ordered cross-run orchestration of scenarios — the
// LoadRunner Enterprise test-set/test-instance analog. A plan materializes one
// test run per enabled entry (in Order), either in parallel or sequentially.
// Sequential runs are created eagerly with honest per-entry partial-failure
// reporting; true dependency-gated sequential *execution* (wait for run N before
// starting N+1) is a follow-up tracked under the execution_planning dimension.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/api/testexec"
	"github.com/jasonczech/apexload/pkg/storage"
)

const (
	defaultExecutionPlanListLimit          = 100
	maxExecutionPlanEntries                = 256
	maxExecutionPlanDataPoolsPerEntry      = 64
	maxExecutionPlanRuntimeOverrideBytes   = 256 << 10
	maxExecutionPlanParameterOverrideBytes = 256 << 10
)

func validExecutionRunMode(mode string) bool {
	return mode == "parallel" || mode == "sequential"
}

// A store foreign-key refusal of a record the request names (a timeslot,
// release or application removed meanwhile) answers 409 (writeError,
// storage.ErrReferenceConflict).
//
// OpenAPI-Responses: 409, 503
func (s *Server) handleCreateExecutionPlan(w http.ResponseWriter, r *http.Request) {
	service := s.executionPlanDomainService()
	if !service.StorageConfigured() {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	if !s.requirePrimaryExecutionLeader(w) {
		return
	}
	fence, err := service.CaptureMutationFence()
	if err != nil {
		if errors.Is(err, errPrimarySlotRequired) {
			writeOwnerSlotMismatchConflict(w, err.Error())
			return
		}
		writeNotExecutionLeader(w, "", nil)
		return
	}
	var plan storage.ExecutionPlan
	if !decodeJSONBody(w, r, &plan) {
		return
	}
	if status, msg := service.Validate(&plan); status != 0 {
		writeError(w, status, msg)
		return
	}
	if msg := executionPlanEntryUnknownRuntimeKeys(&plan, nil); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if msg := executionPlanEntryListedEnvWithoutValue(&plan, nil); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	// execution_plans.project_id is a foreign key (WP4.5); checked here so a
	// missing project is a 400 naming it, not a reference conflict.
	if !s.requireStorableProjectID(w, plan.ProjectID) {
		return
	}
	plan.ID = "exec-plan-" + uuid.New().String()
	plan.ProjectID = normalizeProjectID(plan.ProjectID)
	if plan.RunMode == "" {
		plan.RunMode = "parallel"
	}
	if plan.OverlapPolicy == "" {
		// A new plan does not start a second run over one still running unless
		// it asks to. Plans saved before the policy existed keep allowing it.
		plan.OverlapPolicy = storage.ExecutionPlanOverlapSkip
	}
	plan.Status = "draft"
	if err := service.Create(&plan, fence); err != nil {
		if errors.Is(err, errNotExecutionLeader) {
			writeNotExecutionLeader(w, "", err)
			return
		}
		if errors.Is(err, errPrimarySlotRequired) {
			writeOwnerSlotMismatchConflict(w, err.Error())
			return
		}
		if writeScenarioDeletedConflict(w, err) || writeTimeslotRefusal(w, err) {
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.recordAuditEvent(r, "execution_plan.create", "success", "execution_plan", plan.ID, plan.ProjectID, map[string]any{
		"name": plan.Name, "entries": len(plan.Entries), "run_mode": plan.RunMode,
	})
	writeJSON(w, http.StatusCreated, plan)
}

func (s *Server) handleListExecutionPlans(w http.ResponseWriter, r *http.Request) {
	service := s.executionPlanDomainService()
	limit, offset := parseLimitOffsetQuery(r, defaultExecutionPlanListLimit)
	if !service.StorageConfigured() {
		writeJSON(w, http.StatusOK, map[string]any{"execution_plans": []*storage.ExecutionPlan{}, "count": 0, "limit": limit, "offset": offset})
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	plans, err := service.List(storageListProjectScope(projectID), limit, offset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if plans == nil {
		plans = []*storage.ExecutionPlan{}
	}
	if !strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("include_activity")), "true") {
		masked := maskExecutionPlansForResponse(plans)
		writeJSON(w, http.StatusOK, map[string]any{"execution_plans": masked, "count": len(masked), "limit": limit, "offset": offset})
		return
	}
	// The plan cards show each plan's running, waiting and last-run state.
	// Activity reads the stored plans: an approval's content hash covers the
	// unmasked entry rows, so only the response is masked.
	activities, errs := service.Activities(plans)
	withActivity := make([]executionPlanWithActivity, 0, len(plans))
	for i, plan := range plans {
		if errs[i] != nil {
			slog.Warn("execution plan activity unavailable", "plan_id", plan.ID, "error", errs[i])
		}
		withActivity = append(withActivity, executionPlanWithActivity{ExecutionPlan: maskExecutionPlanForResponse(plan), Activity: activities[i]})
	}
	writeJSON(w, http.StatusOK, map[string]any{"execution_plans": withActivity, "count": len(withActivity), "limit": limit, "offset": offset})
}

func (s *Server) handleGetExecutionPlan(w http.ResponseWriter, r *http.Request) {
	if !s.executionPlanDomainService().StorageConfigured() {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	plan, ok := s.loadExecutionPlan(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, maskExecutionPlanForResponse(plan))
}

// A store foreign-key refusal of a record the request names (a timeslot,
// release or application removed meanwhile) answers 409 (writeError,
// storage.ErrReferenceConflict).
//
// OpenAPI-Responses: 409, 503
func (s *Server) handleUpdateExecutionPlan(w http.ResponseWriter, r *http.Request) {
	service := s.executionPlanDomainService()
	if !service.StorageConfigured() {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	if !s.requirePrimaryExecutionLeader(w) {
		return
	}
	fence, err := service.CaptureMutationFence()
	if err != nil {
		if errors.Is(err, errPrimarySlotRequired) {
			writeOwnerSlotMismatchConflict(w, err.Error())
			return
		}
		writeNotExecutionLeader(w, "", nil)
		return
	}
	existing, ok := s.loadExecutionPlan(w, r)
	if !ok {
		return
	}
	var body executionPlanUpdateRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	req := body.ExecutionPlan
	// A client that predates the release and overlap fields leaves them out;
	// keep the stored values rather than clearing them.
	req.ApplicationID, req.ReleaseID = existing.ApplicationID, existing.ReleaseID
	if body.ReleaseID != nil {
		req.ReleaseID = *body.ReleaseID
		req.ApplicationID = ""
		if body.ApplicationID != nil {
			req.ApplicationID = *body.ApplicationID
		}
	}
	req.OverlapPolicy = existing.OverlapPolicy
	if body.OverlapPolicy != nil {
		req.OverlapPolicy = *body.OverlapPolicy
	}
	expectedRevision := req.Revision
	if expectedRevision <= 0 {
		writeError(w, http.StatusBadRequest, "execution plan revision is required and must be positive")
		return
	}
	req.ID = existing.ID
	req.ProjectID = existing.ProjectID
	req.CreatedAt = existing.CreatedAt
	if status, msg := service.Validate(&req); status != 0 {
		writeError(w, status, msg)
		return
	}
	if msg := executionPlanEntryUnknownRuntimeKeys(&req, existing); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if msg := executionPlanEntryListedEnvWithoutValue(&req, existing); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if req.RunMode == "" {
		req.RunMode = existing.RunMode
	}
	if req.Status == "" {
		req.Status = existing.Status
	}
	if err := service.Update(&req, expectedRevision, fence); err != nil {
		if errors.Is(err, errNotExecutionLeader) {
			writeNotExecutionLeader(w, "", err)
			return
		}
		if errors.Is(err, errPrimarySlotRequired) {
			writeOwnerSlotMismatchConflict(w, err.Error())
			return
		}
		if errors.Is(err, errExecutionPlanRevisionConflict) {
			writeError(w, http.StatusConflict, "execution plan was modified by another request; reload and retry")
			return
		}
		if writeScenarioDeletedConflict(w, err) || writeTimeslotRefusal(w, err) {
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.recordAuditEvent(r, "execution_plan.update", "success", "execution_plan", req.ID, req.ProjectID, map[string]any{"entries": len(req.Entries)})
	writeJSON(w, http.StatusOK, req)
}

// OpenAPI-Responses: 409, 503
func (s *Server) handleDeleteExecutionPlan(w http.ResponseWriter, r *http.Request) {
	service := s.executionPlanDomainService()
	if !service.StorageConfigured() {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	if !s.requirePrimaryExecutionLeader(w) {
		return
	}
	fence, err := service.CaptureMutationFence()
	if err != nil {
		if errors.Is(err, errPrimarySlotRequired) {
			writeOwnerSlotMismatchConflict(w, err.Error())
			return
		}
		writeNotExecutionLeader(w, "", nil)
		return
	}
	id := r.PathValue("id")
	result, projectID, err := service.Delete(id, fence)
	if err != nil {
		if errors.Is(err, errNotExecutionLeader) {
			writeNotExecutionLeader(w, "", err)
			return
		}
		if errors.Is(err, errPrimarySlotRequired) {
			writeOwnerSlotMismatchConflict(w, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	switch result {
	case storage.ExecutionPlanDeleteMissing:
		writeError(w, http.StatusNotFound, "execution plan not found")
		return
	case storage.ExecutionPlanDeleteBlockedByActiveRun:
		writeError(w, http.StatusConflict, "execution plan has a non-terminal run and cannot be deleted")
		return
	case storage.ExecutionPlanDeleteBlockedByMaterializingOccurrence:
		writeError(w, http.StatusConflict, "execution plan has a materializing schedule occurrence and cannot be deleted")
		return
	case storage.ExecutionPlanDeleteDeleted:
	default:
		writeError(w, http.StatusInternalServerError, "execution plan delete returned an unknown result")
		return
	}
	s.recordAuditEvent(r, "execution_plan.delete", "success", "execution_plan", id, projectID, nil)
	writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
}

// executionPlanUpdateRequest is a plan replacement whose release and overlap
// fields are optional: an omitted field keeps the stored value.
type executionPlanUpdateRequest struct {
	storage.ExecutionPlan
	ApplicationID *string `json:"application_id,omitempty"`
	ReleaseID     *string `json:"release_id,omitempty"`
	OverlapPolicy *string `json:"overlap_policy,omitempty"`
}

type executionPlanRunResult struct {
	Order      int    `json:"order"`
	ScenarioID string `json:"scenario_id"`
	TestID     string `json:"test_id,omitempty"`
	Status     string `json:"status"` // created | failed | skipped
	Detail     string `json:"detail,omitempty"`
}

// ExecutionPlanMaterializeResult is the outcome of materializing+running a plan,
// shared by the HTTP handler and the schedule sweep. It is the run as it stood
// when the answer was made: a run accepted while recovery or a retry still
// finishes it reads status running with its entries pending (not counted in
// Created), and its entries' outcomes are known only by reading the run again.
type ExecutionPlanMaterializeResult struct {
	RunID    string
	Status   string
	RunMode  string
	Created  int
	Failed   int
	Results  []executionPlanRunResult
	Blocked  bool
	Approval *storage.ExecutionPlanApproval
	// Overlap is set when the plan's overlap policy kept this run from
	// starting alongside one already in progress.
	Overlap *ExecutionPlanOverlap
}

// MaterializeAndRunExecutionPlan runs a plan once: sequential plans kick off the
// dependency-gated orchestrator; parallel plans stage one queued test per enabled
// entry and persist an eager run snapshot. Attribution is applied when
// attribSubject is non-empty. This is the single entrypoint reused by the manual
// HTTP handler and the recurring execution-plan scheduler; callers are
// responsible for the execution-leader gate (the HTTP handler and the leader-only
// scheduler sweep both satisfy it).
func (tr *TestRunner) MaterializeAndRunExecutionPlan(plan *storage.ExecutionPlan, attribSubject, attribDisplayName string, actors ...testCreationActor) (*ExecutionPlanMaterializeResult, error) {
	return tr.materializeAndRunExecutionPlan(plan, attribSubject, attribDisplayName, "", actors...)
}

func (tr *TestRunner) materializeAndRunExecutionPlan(plan *storage.ExecutionPlan, attribSubject, attribDisplayName, runNameOverride string, actors ...testCreationActor) (*ExecutionPlanMaterializeResult, error) {
	return tr.materializeAndRunExecutionPlanWithRunID(plan, attribSubject, attribDisplayName, runNameOverride, "", actors...)
}

// materializeAndRunExecutionPlanWithRunID is the idempotent scheduler-facing
// variant. A non-empty runIDOverride is anchored before test side effects and is
// reused on occurrence replay after a controller crash.
func (tr *TestRunner) materializeAndRunExecutionPlanWithRunID(plan *storage.ExecutionPlan, attribSubject, attribDisplayName, runNameOverride, runIDOverride string, actors ...testCreationActor) (*ExecutionPlanMaterializeResult, error) {
	if tr != nil && tr.runnerExecutionSlot() != 0 {
		return nil, errPrimarySlotRequired
	}
	leaseTerm, err := tr.captureExecutionLeaseTerm()
	if err != nil {
		return nil, err
	}
	return tr.materializeAndRunExecutionPlanWithRunIDAndTerm(plan, attribSubject, attribDisplayName, runNameOverride, runIDOverride, leaseTerm, actors...)
}

func (tr *TestRunner) materializeAndRunExecutionPlanWithRunIDAndTerm(plan *storage.ExecutionPlan, attribSubject, attribDisplayName, runNameOverride, runIDOverride string, leaseTerm executionLeaseTerm, actors ...testCreationActor) (*ExecutionPlanMaterializeResult, error) {
	if plan == nil {
		return nil, errors.New("execution plan is required")
	}
	if !tr.executionLeaseTermCurrent(leaseTerm) {
		return nil, errNotExecutionLeader
	}
	runIDOverride = strings.TrimSpace(runIDOverride)
	if runIDOverride == "" {
		// If a former leader committed the approval claim but stopped before the
		// run anchor, resume that exact final run ID. Two concurrent rescuers are
		// still serialized by the create-only run anchor, so this closes the
		// claim/anchor crash window without allowing one approval to fund two runs.
		recoveryRunID, err := tr.executionPlanApprovalRunIDAwaitingAnchor(plan)
		if err != nil {
			return nil, executionPlanPersistenceError("recover execution-plan approval claim", err)
		}
		runIDOverride = recoveryRunID
		if runIDOverride == "" {
			runIDOverride = "exec-plan-run-" + uuid.New().String()
		}
	}
	if runIDOverride != "" && tr.execPlanRunStore != nil {
		existing, err := tr.execPlanRunStore.GetExecutionPlanRun(runIDOverride)
		switch {
		case err == nil && existing != nil:
			if existing.PlanID != plan.ID || normalizeProjectID(existing.ProjectID) != normalizeProjectID(plan.ProjectID) || existing.RunMode != plan.RunMode {
				return nil, fmt.Errorf("execution-plan run id %q is already used by another materialization", runIDOverride)
			}
			if err := tr.executionPlanRunRollingBackError(existing); err != nil {
				return nil, err
			}
			tr.handoffParallelExecutionPlanTestsWithTerm(existing, leaseTerm)
			return executionPlanMaterializeResultFromRun(existing), nil
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return nil, executionPlanPersistenceError("check preassigned execution-plan run id", err)
		}
	}
	if err := tr.checkArchivedExecutionPlan(plan); err != nil {
		return nil, err
	}
	// One start of this plan at a time: the overlap check below must see the
	// run anchored by any start that passed it first.
	unlockStart := tr.lockExecutionPlanStart(plan.ID)
	defer unlockStart()
	overlap, err := tr.executionPlanOverlap(plan, runIDOverride)
	if err != nil {
		return nil, err
	}
	if overlap != nil {
		return &ExecutionPlanMaterializeResult{Status: "plan_running", RunMode: plan.RunMode, Overlap: overlap}, nil
	}
	runName := strings.TrimSpace(runNameOverride)
	if runName == "" {
		runName = strings.TrimSpace(plan.Name)
	}
	creationActor := executionPlanCreationActor(attribSubject, attribDisplayName, actors...)
	if err := tr.preflightExecutionPlanRuntimeSecretAuthority(plan, runName, runIDOverride, creationActor); err != nil {
		return nil, err
	}
	// Governance gate: a plan whose aggregate peak exceeds the project VUser quota
	// requires a project-admin approval before it can run.
	gateApproval, blocked, err := tr.executionPlanRunGateWithTerm(plan, attribSubject, leaseTerm, runIDOverride)
	if err != nil {
		return nil, err
	}
	if blocked {
		return &ExecutionPlanMaterializeResult{Status: "blocked", RunMode: plan.RunMode, Blocked: true, Approval: gateApproval}, nil
	}
	// Atomically CLAIM the authorizing approval BEFORE any side effects, so two
	// concurrent runs (e.g. a manual run racing the scheduler sweep) cannot both
	// consume one approval and a run can never proceed on an unclaimed approval.
	if gateApproval != nil {
		claimRunID := runIDOverride
		claimed := claimRunID != "" && gateApproval.RunID == claimRunID
		if !claimed {
			var err error
			claimed, err = tr.claimExecutionPlanApprovalWithTerm(gateApproval.ID, claimRunID, time.Now().UTC(), leaseTerm)
			if err != nil {
				return nil, err
			}
			if !claimed {
				// A takeover can race the final claim write from the former
				// leader. Treat an approval already stamped with this exact
				// idempotency key as ours; it remains unusable by every other run.
				fresh, loadErr := tr.execPlanScheduleStore.GetExecutionPlanApproval(gateApproval.ID)
				if loadErr != nil {
					return nil, loadErr
				}
				if fresh != nil && fresh.Status == "approved" && fresh.RunID == runIDOverride {
					gateApproval = fresh
					claimed = true
				}
			}
		}
		if !claimed {
			return &ExecutionPlanMaterializeResult{Status: "blocked", RunMode: plan.RunMode, Blocked: true, Approval: gateApproval}, nil
		}
	}

	var result *ExecutionPlanMaterializeResult
	if plan.RunMode == "sequential" {
		run, err := tr.startExecutionPlanRunWithIDAndTermActor(plan, attribSubject, attribDisplayName, runName, runIDOverride, leaseTerm, creationActor, gateApproval)
		if err != nil {
			return nil, err
		}
		results := make([]executionPlanRunResult, 0, len(run.Entries))
		for _, e := range run.Entries {
			results = append(results, executionPlanRunResult{Order: e.Order, ScenarioID: e.ScenarioID, TestID: e.TestID, Status: e.Status, Detail: e.Detail})
		}
		result = &ExecutionPlanMaterializeResult{RunID: run.ID, Status: run.Status, RunMode: "sequential", Results: results}
		tr.consumeExecutionPlanApprovalWithTerm(gateApproval, result.RunID, leaseTerm)
		return result, nil
	}

	entries := make([]storage.ExecutionPlanEntry, len(plan.Entries))
	copy(entries, plan.Entries)
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Order < entries[j].Order })

	now := atMicrosecond(time.Now().UTC())
	runID := runIDOverride
	applicationID, releaseID := executionPlanReleaseContext(plan, nil)
	initialEntries := make([]storage.ExecutionPlanRunEntry, 0, len(entries))
	anchorTimeslotUsed := false
	for entryIndex, entry := range entries {
		status := "pending"
		detail := ""
		testID := ""
		effectiveTimeslot := entry.TimeslotID
		if !entry.IsEnabled() {
			status, detail = "skipped", "entry disabled"
		} else {
			testID = executionPlanEntryTestID(runID, entryIndex, entry.Order)
			if trimPtr(effectiveTimeslot) == "" && !anchorTimeslotUsed && trimPtr(plan.TimeslotID) != "" {
				effectiveTimeslot = plan.TimeslotID
				anchorTimeslotUsed = true
			}
		}
		snapshot := executionPlanRunEntrySnapshot(entry, runName, attribSubject, attribDisplayName, effectiveTimeslot, gateApproval, creationActor)
		snapshot.TestID = testID
		snapshot.Status = status
		snapshot.Detail = detail
		snapshot.MaterializationKey = executionPlanEntryMaterializationKey(runID, entryIndex, entry.Order)
		snapshot.PlanName = strings.TrimSpace(plan.Name)
		snapshot.ApplicationID, snapshot.ReleaseID = applicationID, releaseID
		initialEntries = append(initialEntries, snapshot)
	}
	// Anchor the parallel materialization before creating any tests. If storage is
	// unavailable the handler fails without emitting test-created side effects.
	anchor := &storage.ExecutionPlanRun{
		ID: runID, PlanID: plan.ID, ProjectID: normalizeProjectID(plan.ProjectID),
		RunMode: "parallel", Status: "running", Entries: initialEntries,
		CreatedAt: now, UpdatedAt: now,
	}
	// From the anchor write to the final transition (or its rollback) the
	// running row is this materialization in progress, not an interrupted one:
	// plan recovery passes of this term (a deferred sequential start's retry,
	// a project update's reconcile) leave it alone while the hold lasts.
	releaseHold := tr.holdExecutionPlanRunMaterialization(runID, leaseTerm)
	// anchorLeftRunning is set while this materialization owns a running
	// anchor it has not yet closed or handed to a record retry. A recovery
	// pass of this term that ran while the hold lasted skipped the run, and
	// nothing else would come back for it: when the materialization gives up
	// with the anchor still running, it asks for a pass once the hold is gone.
	anchorLeftRunning := false
	// abandoned is set once this materialization gives up and reports an
	// error to its caller (markParallelMaterializationAbandoned): the run must
	// then end rolled back, never be completed and started by recovery. While
	// the hold lasts, it tries to close the run itself.
	abandoned := false
	defer func() {
		if anchorLeftRunning && abandoned {
			if err := tr.closeAbandonedParallelExecutionPlanRun(runID, leaseTerm); err == nil {
				anchorLeftRunning = false
			} else {
				slog.Warn("abandoned parallel execution-plan run was not rolled back yet; a recovery pass will", "run_id", runID, "error", err)
			}
		}
		releaseHold()
		if anchorLeftRunning {
			tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
		}
	}()
	// giveUp ends a materialization that cannot go on, so that its answer
	// and what becomes of the run agree (an error answer means nothing of the
	// run executes; a caller that is told the run failed may retry it under a
	// new run id, and both would run). The answer is an error only once that
	// holds durably (abandonExecutionPlanRunDurably): with the term confirmed
	// current, the running anchor carries the abandonment marker (or, when
	// the anchor's create did not land, a closed record stands in its place).
	// The run is then abandoned: this term rolls it back (in the deferred
	// close, or in the recovery pass that close asks for), and so does any
	// controller that recovers it later, so no entry runs and the approval
	// is not consumed. The caller gets cause.
	//
	// Otherwise (the term ended, the lease stayed unreadable, or the marker
	// could not be written) recovery continues the unmarked anchor: the next
	// term's, or this term's in the pass the deferred cleanup asks for. The
	// run executes, so the caller gets it as accepted (still running), not an
	// error it could not honour. That needs a run that may exist: when no row
	// could be read, it goes on only if the anchor was written or its failed
	// create may have committed unseen (answerUnseenExecutionPlanRun); on
	// SQLite a failed create did not, and the caller gets the error.
	anchorWritten := false
	giveUp := func(cause error) (*ExecutionPlanMaterializeResult, error) {
		switch tr.abandonExecutionPlanRunDurably(anchor, leaseTerm) {
		case executionPlanRunAbandoned:
			abandoned = true
			tr.markParallelMaterializationAbandoned(runID)
			return nil, cause
		case executionPlanRunUnseen:
			if unanchoredErr := tr.answerUnseenExecutionPlanRun(anchorWritten, cause); unanchoredErr != nil {
				// No row exists and none will: nothing is left running.
				anchorLeftRunning = false
				return nil, unanchoredErr
			}
		}
		return tr.acceptedExecutionPlanRunResult(runID, anchor), nil
	}
	createdAnchor, err := tr.createExecutionPlanRunDurableWithTerm(anchor, leaseTerm)
	anchorWritten = err == nil && createdAnchor
	if err != nil {
		// The anchor may exist although its create failed (the reply was
		// lost, and so was the read that reconciles it): giveUp decides from
		// what is stored, and the deferred close rolls back an anchor that
		// does exist.
		anchorLeftRunning = true
		return giveUp(executionPlanPersistenceError("persist parallel execution-plan run before materialization", err))
	}
	anchorLeftRunning = createdAnchor
	if !createdAnchor {
		releaseHold()
		existing, err := tr.loadExistingExecutionPlanRun(runID, plan.ID, plan.ProjectID, "parallel")
		if err != nil {
			return nil, err
		}
		if err := tr.executionPlanRunRollingBackError(existing); err != nil {
			return nil, err
		}
		if existing.Status == "running" {
			// Another controller's anchor, possibly interrupted. A recovery
			// pass that saw it while the hold above was taken skipped it; run
			// one now.
			tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
		}
		tr.handoffParallelExecutionPlanTestsWithTerm(existing, leaseTerm)
		return executionPlanMaterializeResultFromRun(existing), nil
	}
	runRevision := anchor.Revision
	runEntries := make([]storage.ExecutionPlanRunEntry, 0, len(entries))
	createdTests := make([]*ManagedTest, 0, len(entries))
	created, failed := 0, 0
	planTimeslotUsed := false
	for entryIndex, entry := range entries {
		testID := executionPlanEntryTestID(runID, entryIndex, entry.Order)
		runEntry := initialEntries[entryIndex]
		if !entry.IsEnabled() {
			runEntry.TestID, runEntry.Status, runEntry.Detail = "", "skipped", "entry disabled"
			runEntries = append(runEntries, runEntry)
			continue
		}
		var planTimeslot *string
		if trimPtr(entry.TimeslotID) == "" && !planTimeslotUsed && trimPtr(plan.TimeslotID) != "" {
			planTimeslot = plan.TimeslotID
			planTimeslotUsed = true
		}
		err := tr.validateExecutionPlanApprovalMaterialization(plan.ID, runID, gateApproval)
		var createRequest CreateTestRequest
		if err == nil {
			createRequest, err = buildPlanEntryCreateRequest(runName, plan.ProjectID, planTimeslot, entry, creationActor)
			if err == nil {
				createRequest.MaterializationKey = runEntry.MaterializationKey
				createRequest.ExecutionPlanApproval = gateApproval
				executionPlanRunEntryContext(anchor, plan.Name, entryIndex).apply(&createRequest, entry.Order)
			}
		}
		var test *ManagedTest
		if err == nil {
			test, err = tr.createTestWithIDAndTerm(createRequest, false, testID, leaseTerm)
		}
		if err == nil {
			err = tr.validateExecutionPlanApprovalMaterialization(plan.ID, runID, gateApproval)
		}
		if err != nil {
			// Only a term known to have ended, or a refusal for leadership,
			// stops the loop here. A lease that could not be read while the
			// entry failed for its own reason does not hide that reason:
			// the entry fails as usual.
			if errors.Is(err, errNotExecutionLeader) || errors.Is(err, errStartAdmissionEvidenceStale) || tr.executionLeaseTermEnded(leaseTerm) {
				if errors.Is(err, errStartAdmissionEvidenceStale) {
					return giveUp(err)
				}
				return giveUp(errNotExecutionLeader)
			}
			if test != nil {
				if failErr := tr.failExecutionPlanStagedTestWithTerm(testID, err.Error(), leaseTerm, test.MaterializationKey); failErr != nil {
					// Giving up with this entry's test still QUEUED and the
					// anchor running.
					return giveUp(errors.Join(err, failErr))
				}
			}
			failed++
			runEntry.Status, runEntry.Detail = "failed", err.Error()
		} else {
			// A lease that cannot be read here is not a reason to stop: the
			// next create and the final transition are fenced by the term
			// and decide.
			if tr.executionLeaseTermEnded(leaseTerm) {
				return giveUp(errNotExecutionLeader)
			}
			created++
			createdTests = append(createdTests, test)
			runEntry.Status, runEntry.TestID = "created", test.ID
			if strings.TrimSpace(attribSubject) != "" {
				tr.AttributeTestCreated(test.ID, attribSubject, attribDisplayName)
			}
			tr.AttributeTestExecutionPlanApproval(test.ID, gateApproval)
		}
		runEntries = append(runEntries, runEntry)
	}

	if hook := tr.parallelPlanBeforeFinalTransitionHook; hook != nil {
		hook(runID)
	}
	runStatus := "completed"
	if failed > 0 {
		runStatus = "failed"
	} else {
		for i := range runEntries {
			if runEntries[i].Status == "created" && runEntries[i].Detail == "" {
				runEntries[i].Detail = executionPlanEntryAwaitingGenerator
			}
		}
	}
	finalRun := &storage.ExecutionPlanRun{
		ID:          runID,
		PlanID:      plan.ID,
		ProjectID:   normalizeProjectID(plan.ProjectID),
		RunMode:     "parallel",
		Status:      runStatus,
		Entries:     runEntries,
		Revision:    runRevision,
		CreatedAt:   now,
		UpdatedAt:   now,
		CompletedAt: &now,
	}
	if err := tr.persistExecutionPlanRunDurableWithTerm(finalRun, leaseTerm); err != nil {
		persistErr := executionPlanPersistenceError("persist completed parallel execution-plan run", err)
		if tr.executionLeaseTermEnded(leaseTerm) {
			return giveUp(persistErr)
		}
		if errors.Is(err, errExecutionPlanRunCommitUnknown) {
			// A lost commit response is not proof that the final transition failed.
			// Keep the silently staged tests intact and reconcile the exact snapshot;
			// deleting them could corrupt a run the database already accepted.
			// The retry owns the final transition now, so it keeps the run held
			// (and asks for a recovery pass if it gives up).
			//
			// The run executes either way: the retry commits this snapshot and
			// hands its tests off, or the recovery pass it asks for finishes the
			// materialization from the anchor. So the caller gets the run, not
			// an error.
			anchorLeftRunning = false
			tr.enqueueExecutionPlanRunRecordRetryHoldingWithTerm(finalRun, func() {
				for _, test := range createdTests {
					tr.broadcastEvent("test_created", cloneManagedTestLifecycleEvent(test))
				}
				tr.consumeExecutionPlanApprovalWithTerm(gateApproval, finalRun.ID, leaseTerm)
				tr.handoffParallelExecutionPlanTestsWithTerm(finalRun, leaseTerm)
				tr.broadcastExecutionPlanEvent("execution_plan_run_finished", finalRun, nil)
			}, leaseTerm, tr.holdExecutionPlanRunMaterialization(runID, leaseTerm))
			// The answer is the run as stored now (the anchor, still running,
			// until the retry commits): an entry this snapshot records failed
			// may still be created and run by recovery.
			return tr.acceptedExecutionPlanRunResult(runID, anchor), nil
		}
		// The final transition was refused or lost to another write (also
		// when the lease could not be read: the term may still be current).
		// The run is abandoned if giveUp can make that durable, and then the
		// deferred close rolls it back (every staged test ends FAILED and the
		// run fails with the interrupted token), or the recovery pass it asks
		// for does. Otherwise recovery finishes it from the anchor.
		return giveUp(persistErr)
	}
	anchorLeftRunning = false
	for _, test := range createdTests {
		tr.broadcastEvent("test_created", cloneManagedTestLifecycleEvent(test))
	}
	tr.consumeExecutionPlanApprovalWithTerm(gateApproval, finalRun.ID, leaseTerm)
	tr.handoffParallelExecutionPlanTestsWithTerm(finalRun, leaseTerm)
	tr.broadcastExecutionPlanEvent("execution_plan_run_finished", finalRun, nil)
	result = executionPlanMaterializeResultFromRun(finalRun)
	return result, nil
}

// executionPlanEntryAwaitingGenerator is the Detail of a materialized
// parallel entry whose start was refused before admission for a passing
// reason (executionPlanStartDeferred): no load generator accepted the
// execution term (HA-20), or the lease was renewing inside the fence
// headroom. The entry stays "created" and its test QUEUED until a start is
// admitted.
const executionPlanEntryAwaitingGenerator = "waiting to be admitted: no load generator accepts the execution term yet; the test starts once one does"

// resumeParallelExecutionPlanRunsAwaitingGenerator hands every parallel plan
// run with an entry marked executionPlanEntryAwaitingGenerator back to
// admission under leaseTerm. The retry that deferred it was bound to the term
// that has since ended: an in-place rotation after the generators let its
// generation lapse, or a takeover by another controller. Only marked entries
// qualify, so a staged test whose handoff was never refused is not started
// here.
func (tr *TestRunner) resumeParallelExecutionPlanRunsAwaitingGenerator(leaseTerm executionLeaseTerm) error {
	if tr == nil || tr.execPlanRunStore == nil {
		return nil
	}
	runIDs := make(map[string]struct{})
	tr.mu.RLock()
	for _, test := range tr.tests {
		if test == nil || test.ExecutionPlan == nil {
			continue
		}
		status := strings.ToUpper(strings.TrimSpace(test.Status))
		unstartedShakeout := (status == "SHAKEOUT" || status == "INITIALIZING") && test.StartedAt == nil
		if status != "QUEUED" && status != "SHAKEOUT_REVIEW" && status != "FAILED" && status != "ABORTED" && !unstartedShakeout {
			continue
		}
		if runID := strings.TrimSpace(test.ExecutionPlan.PlanRunID); runID != "" {
			runIDs[runID] = struct{}{}
		}
	}
	tr.mu.RUnlock()
	var loadErr error
	for runID := range runIDs {
		if !tr.executionLeaseTermCurrent(leaseTerm) {
			return errNotExecutionLeader
		}
		run, err := tr.execPlanRunStore.GetExecutionPlanRun(runID)
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				loadErr = errors.Join(loadErr, executionPlanPersistenceError("load parallel execution-plan run "+runID+" awaiting a load generator", err))
			}
			continue
		}
		if run == nil || run.RunMode != "parallel" || run.Status == "running" || run.Status == "failed" {
			// A failed run admits nothing more: no deferred entry of it may
			// run later.
			continue
		}
		for _, entry := range run.Entries {
			if entry.Status == "created" && !entry.Stopped && (entry.Detail == executionPlanEntryAwaitingGenerator || tr.parallelPlanEntryNeedsTakeoverHandoff(entry.TestID)) {
				// Through the per-run retry worker, so this never races a
				// handoff of the same run already retrying under this term.
				tr.enqueueParallelExecutionPlanPromotionRetryWithTerm(run.ID, leaseTerm)
				break
			}
		}
	}
	return loadErr
}

func (tr *TestRunner) parallelPlanEntryNeedsTakeoverHandoff(testID string) bool {
	if tr == nil || strings.TrimSpace(testID) == "" {
		return false
	}
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	t := tr.tests[strings.TrimSpace(testID)]
	if t == nil || t.StartedAt != nil {
		return false
	}
	status := strings.ToUpper(strings.TrimSpace(t.Status))
	ps := managedTestEffectivePlacementState(t)
	switch status {
	case "QUEUED":
		return ps == "granted" || ps == "in_window" || ps == "bound_idle"
	case "SHAKEOUT", "SHAKEOUT_REVIEW", "FAILED", "ABORTED":
		return true
	case "INITIALIZING":
		return tr.scaleOutEnabled && t.executionSlot >= 1 && ps == "in_window"
	default:
		return false
	}
}

// handoffParallelExecutionPlanTestsWithTerm moves a durably materialized
// parallel plan into the ordinary fair-share queue immediately. Before this
// handoff, an idle controller could leave every staged test queued until an
// unrelated completion or leadership event happened to trigger promotion.
func (tr *TestRunner) handoffParallelExecutionPlanTestsWithTerm(run *storage.ExecutionPlanRun, leaseTerm executionLeaseTerm) {
	if run == nil || run.RunMode != "parallel" {
		return
	}
	if err := tr.handoffParallelExecutionPlanTestsOnceWithTerm(run, leaseTerm); err != nil {
		if errors.Is(err, errNotExecutionLeader) {
			return
		}
		slog.Warn("parallel execution-plan queue handoff failed", "run_id", run.ID, "error", err)
		tr.enqueueParallelExecutionPlanPromotionRetryWithTerm(run.ID, leaseTerm)
	}
}

func (tr *TestRunner) handoffParallelExecutionPlanTestsOnceWithTerm(run *storage.ExecutionPlanRun, leaseTerm executionLeaseTerm) error {
	if run == nil || run.RunMode != "parallel" {
		return nil
	}
	if !tr.executionLeaseTermCurrent(leaseTerm) {
		return errNotExecutionLeader
	}
	type admissionCandidate struct {
		index  int
		entry  storage.ExecutionPlanRunEntry
		testID string
		status string
		// waiting: the entry carries executionPlanEntryAwaitingGenerator, an
		// earlier pass deferred its start.
		waiting bool
		// exists: the test was still loaded after the start attempt; ran:
		// it has run (StartedAt set).
		exists         bool
		ran            bool
		placementState string
	}
	type admissionOutcome struct {
		admissionCandidate
		err error
	}
	reconciled := cloneExecutionPlanRunRecord(run)
	changed := false        // an admission failure this pass: the run fails as a whole
	entryEnded := false     // an entry failed on its own: only that entry fails
	markersChanged := false // waiting markers set or cleared
	hasPending := false
	var notLoaded error
	// waitingNotLoaded: waiting entries whose test is not loaded but whose
	// row still waits to start; neverRan: entries whose test failed before
	// it ran, judged once no entry waits.
	type neverRanEntry struct {
		index  int
		detail string
	}
	var waitingNotLoaded []int
	var neverRan []neverRanEntry
	failEntry := func(index int, detail string) {
		reconciled.Entries[index].Status = "failed"
		reconciled.Entries[index].Detail = detail
		entryEnded = true
	}
	// clearWaiting records an entry admitted elsewhere or earlier: it no
	// longer waits, and its outcome is the test's own.
	clearWaiting := func(index int, status string) {
		if reconciled.Entries[index].Detail == executionPlanEntryAwaitingGenerator {
			reconciled.Entries[index].Detail = ""
			markersChanged = true
		}
		if status == "PENDING" {
			hasPending = true
		}
	}
	candidates := make([]admissionCandidate, 0, len(run.Entries))
	inFlightGrants := make([]int, 0)
	var grantUnavailableErr error
	for i, entry := range run.Entries {
		testID := strings.TrimSpace(entry.TestID)
		if entry.Status != "created" || testID == "" || entry.Stopped {
			// A stopped entry belongs to Stop plan, not to admission.
			continue
		}
		waiting := entry.Detail == executionPlanEntryAwaitingGenerator
		ownSlot := tr.runnerExecutionSlot()
		tr.mu.RLock()
		cur := tr.tests[testID]
		needForeignRefresh := (tr.leadership != nil || tr.scaleOutEnabled) && tr.testStore != nil && cur != nil &&
			(managedTestEffectiveOwnerSlot(cur) != ownSlot ||
				cur.executionSlot != ownSlot ||
				(managedTestEffectivePlacementState(cur) == "granted" && cur.grantSlot != ownSlot && cur.grantOwnerID != "" && cur.grantGeneration > 0))
		tr.mu.RUnlock()
		if needForeignRefresh {
			tr.refreshTestProjectionFromStore(testID)
		}
		tr.mu.RLock()
		test := tr.tests[testID]
		status, detail, ran := "", "", false
		ps, grantSlot, grantID := "", 0, ""
		execSlot, workerExecGen := 0, uint64(0)
		if test != nil {
			status, detail, ran = test.Status, strings.TrimSpace(test.Error), test.StartedAt != nil
			ps = managedTestEffectivePlacementState(test)
			grantSlot = test.grantSlot
			grantID = test.grantID
			execSlot = test.executionSlot
			workerExecGen = effectiveRemoteWorkerExecutionGeneration(test)
		}
		tr.mu.RUnlock()
		row := executionPlanTestRowAwaitsStart
		var rowErr error
		if test == nil {
			row, rowErr = tr.executionPlanTestRow(testID)
		}
		switch {
		case test == nil && rowErr == nil && row == executionPlanTestRowDeleted && waiting:
			// Deleted while it waited for admission: it can never run. Only
			// this entry fails; its siblings still start.
			failEntry(i, "the test was deleted while it waited for a usable load generator")
		case test == nil && (rowErr != nil || row == executionPlanTestRowAwaitsStart):
			// Not loaded yet, its durable row still waiting to start: retried,
			// without holding back the others.
			notLoaded = errors.Join(notLoaded, firstNonNilError(rowErr, fmt.Errorf("materialized parallel execution-plan test %s is not loaded", testID)))
			if waiting {
				waitingNotLoaded = append(waitingNotLoaded, i)
			}
		case test == nil:
			// Deleted after it was admitted, or started or ended without
			// being loaded here: nothing left to admit, and its outcome is
			// its own.
			clearWaiting(i, "")
		case status == "QUEUED" && (ps == "granted" || ps == "in_window"):
			if ps == "granted" && grantSlot >= 1 && grantID != "" {
				tr.sendBestEffortGrantWake(grantSlot, testID, grantID)
			}
			inFlightGrants = append(inFlightGrants, i)
			if grantUnavailableErr == nil {
				grantUnavailableErr = &remoteGrantAdmissionUnavailableError{
					message: fmt.Sprintf("parallel execution-plan test %s has in-flight placement %s; awaiting worker verdict", testID, ps),
				}
			}
		case status == "QUEUED":
			candidates = append(candidates, admissionCandidate{index: i, entry: entry, testID: testID, status: status, waiting: waiting, placementState: ps})
		case ran:
			// It ran (started here or by hand): its outcome is its own.
			clearWaiting(i, status)
		case status == "SHAKEOUT_REVIEW":
			msg := firstNonEmpty(detail, "script shakeout evidence failed; full load test has not started")
			if waiting {
				failEntry(i, msg)
			} else {
				neverRan = append(neverRan, neverRanEntry{index: i, detail: msg})
			}
		case status == "SHAKEOUT" || status == "INITIALIZING":
			if tr.scaleOutEnabled && tr.runnerExecutionSlot() == 0 && execSlot >= 1 && ps == "in_window" {
				active, leaseErr := tr.remoteWorkerInWindowLeaseActiveState(context.Background(), execSlot, workerExecGen)
				if leaseErr != nil {
					return errors.Join(errStartAdmissionEvidenceStale, leaseErr)
				}
				if !active {
					causeMsg := "worker controller lost slot lease during " + strings.ToLower(strings.TrimSpace(status))
					if failErr := tr.failExecutionPlanStagedTestWithTerm(testID, causeMsg, leaseTerm, entry.MaterializationKey); failErr != nil && !errors.Is(failErr, errExecutionPlanTestOwnership) {
						return errors.Join(errors.New(causeMsg), failErr)
					}
					if waiting {
						failEntry(i, causeMsg)
					} else {
						neverRan = append(neverRan, neverRanEntry{index: i, detail: causeMsg})
					}
					continue
				}
			}
			if status == "SHAKEOUT" || waiting || (tr.scaleOutEnabled && tr.runnerExecutionSlot() == 0 && execSlot >= 1 && ps == "in_window") {
				inFlightGrants = append(inFlightGrants, i)
				if grantUnavailableErr == nil {
					grantUnavailableErr = &remoteGrantAdmissionUnavailableError{
						message: fmt.Sprintf("parallel execution-plan test %s is in %s; awaiting outcome", testID, status),
					}
				}
			}
		case waiting && isTerminalTestStatus(status):
			// Aborted (or otherwise ended) while it waited, without running:
			// only this entry fails.
			failEntry(i, firstNonEmpty(detail, "the test ended while it waited for a usable load generator"))
		case status == "FAILED" || status == "ABORTED":
			// Failed before it ever ran: an admission failure an earlier pass
			// could not record (its run write's reply was lost), or a failure
			// during initialization after an earlier pass admitted it. Only
			// this entry fails, and only once no entry waits any more: while
			// entries wait the run is not judged.
			neverRan = append(neverRan, neverRanEntry{index: i, detail: detail})
		default:
			// Admitted by an earlier pass (or started elsewhere): not judged
			// again here.
			clearWaiting(i, status)
		}
	}

	// Start admission concurrently so synchronous script shakeout in one entry
	// does not serialize a nominally parallel plan. The worker cap bounds CPU,
	// browser, and persistence pressure for very large plans.
	const maxParallelPlanAdmissionWorkers = 8
	outcomes := make(chan admissionOutcome, len(candidates))
	semaphore := make(chan struct{}, maxParallelPlanAdmissionWorkers)
	var wait sync.WaitGroup
	for _, candidate := range candidates {
		candidate := candidate
		wait.Add(1)
		go func() {
			defer wait.Done()
			semaphore <- struct{}{}
			err := tr.startExecutionPlanTestWithTerm(candidate.testID, leaseTerm)
			<-semaphore
			tr.mu.RLock()
			current := tr.tests[candidate.testID]
			candidate.exists = current != nil
			if current != nil {
				candidate.status = current.Status
				candidate.ran = current.StartedAt != nil
				candidate.placementState = managedTestEffectivePlacementState(current)
			}
			tr.mu.RUnlock()
			outcomes <- admissionOutcome{admissionCandidate: candidate, err: err}
		}()
	}
	wait.Wait()
	close(outcomes)

	collected := make([]admissionOutcome, 0, len(candidates))
	deferred := make([]admissionOutcome, 0)
	for outcome := range outcomes {
		if errors.Is(outcome.err, errNotExecutionLeader) {
			return outcome.err
		}
		var grantUnavailable *remoteGrantAdmissionUnavailableError
		if errors.As(outcome.err, &grantUnavailable) && (outcome.placementState == "granted" || outcome.placementState == "in_window") {
			inFlightGrants = append(inFlightGrants, outcome.index)
			if grantUnavailableErr == nil {
				grantUnavailableErr = outcome.err
			}
			continue
		}
		if executionPlanStartDeferred(outcome.err) {
			// Refused before admission for a passing reason (no usable
			// generator, or the fence headroom): the test is still QUEUED.
			// Unless the run fails anyway, leave its entry "created" for the
			// promotion retry.
			deferred = append(deferred, outcome)
			continue
		}
		if errors.Is(outcome.err, errStartAdmissionEvidenceStale) {
			return outcome.err
		}
		if outcome.err != nil {
			switch {
			case !outcome.exists:
				// Deleted between the classification and the start.
				if outcome.waiting {
					failEntry(outcome.index, "the test was deleted while it waited for a usable load generator")
				}
				continue
			case testexec.IsNotStartableError(outcome.err) && (outcome.ran || (outcome.status != "QUEUED" && outcome.status != "PENDING" && !isTerminalTestStatus(outcome.status))):
				// Started elsewhere (by hand) between the classification
				// and this start, which therefore found it not startable:
				// it has run (it may even have finished already) or is
				// still starting. Not this pass's admission, and never
				// terminalized here.
				clearWaiting(outcome.index, outcome.status)
				continue
			}
		}
		collected = append(collected, outcome)
	}
	for _, outcome := range collected {
		if outcome.err != nil || outcome.status == "FAILED" || outcome.status == "ABORTED" || outcome.status == "SHAKEOUT_REVIEW" {
			changed = true
		}
	}
	retryAdmission := false
	if changed {
		// The run fails as a whole: a deferred entry must not run later, nor
		// a waiting one whose test this pass could not load.
		collected = append(collected, deferred...)
		for _, index := range waitingNotLoaded {
			reconciled.Entries[index].Status = "failed"
			reconciled.Entries[index].Detail = "the execution-plan run failed before this entry was admitted"
		}
		waitingNotLoaded = nil
	} else {
		retryAdmission = len(deferred) > 0 || len(inFlightGrants) > 0
		// Mark deferred entries durably: the retry below is bound to this
		// term, and the generators refusing it is exactly what precedes a
		// term rotation. Reconciliation under the next term (or another
		// controller's) re-drives marked entries only.
		for _, outcome := range deferred {
			if reconciled.Entries[outcome.index].Detail != executionPlanEntryAwaitingGenerator {
				reconciled.Entries[outcome.index].Detail = executionPlanEntryAwaitingGenerator
				markersChanged = true
			}
		}
		for _, idx := range inFlightGrants {
			if reconciled.Entries[idx].Detail != executionPlanEntryAwaitingGenerator {
				reconciled.Entries[idx].Detail = executionPlanEntryAwaitingGenerator
				markersChanged = true
			}
		}
	}
	for _, outcome := range collected {
		if outcome.err != nil {
			// Admission errors are terminal for this materialization. Otherwise a
			// QUEUED/PENDING row could run later even though the plan snapshot was
			// already returned as completed. (A test started elsewhere was set
			// aside above.)
			if !isTerminalTestStatus(outcome.status) && outcome.status != "SHAKEOUT_REVIEW" {
				if failErr := tr.failExecutionPlanStagedTestWithTerm(outcome.testID, outcome.err.Error(), leaseTerm, outcome.entry.MaterializationKey); failErr != nil {
					return errors.Join(fmt.Errorf("start materialized parallel execution-plan test %s: %w", outcome.testID, outcome.err), failErr)
				}
			}
			reconciled.Entries[outcome.index].Status = "failed"
			reconciled.Entries[outcome.index].Detail = outcome.err.Error()
			continue
		}
		switch outcome.status {
		case "PENDING":
			hasPending = true
		case "FAILED", "ABORTED", "SHAKEOUT_REVIEW":
			tr.mu.RLock()
			current := tr.tests[outcome.testID]
			detail := ""
			if current != nil {
				detail = strings.TrimSpace(current.Error)
			}
			tr.mu.RUnlock()
			reconciled.Entries[outcome.index].Status = "failed"
			fallback := "materialized test failed before execution admission"
			if outcome.status == "SHAKEOUT_REVIEW" {
				fallback = "script shakeout evidence failed; full load test has not started"
			}
			reconciled.Entries[outcome.index].Detail = firstNonEmpty(detail, fallback)
			continue
		}
		if outcome.waiting {
			// Admitted now: no longer waiting.
			reconciled.Entries[outcome.index].Detail = ""
			markersChanged = true
		}
	}
	// Nothing waits any more once no start was deferred and no waiting
	// entry is left unloaded: only then are never-run failures judged and
	// the run's outcome settled from all of its entries.
	settled := changed || (!retryAdmission && len(waitingNotLoaded) == 0)
	if settled {
		for _, entry := range neverRan {
			failEntry(entry.index, firstNonEmpty(entry.detail, "materialized test failed before execution admission"))
		}
	}
	statusChanged := !changed && settled && reconciled.Status != "failed" && executionPlanRunHasFailedEntry(reconciled)
	switch {
	case changed:
		now := atMicrosecond(time.Now().UTC())
		reconciled.Status = "failed"
		reconciled.UpdatedAt = now
		reconciled.CompletedAt = &now
		reconciled.TransitionToken = ""
		if err := tr.persistExecutionPlanRunDurableWithTerm(reconciled, leaseTerm); err != nil {
			return executionPlanPersistenceError("persist parallel execution-plan admission failure", err)
		}
		*run = *reconciled
	case entryEnded || markersChanged || statusChanged:
		now := atMicrosecond(time.Now().UTC())
		// The run's outcome is settled once no entry waits any more: failed
		// when an entry failed. While entries still wait it keeps its status.
		if statusChanged || (settled && reconciled.Status != "failed" && executionPlanRunHasFailedEntry(reconciled)) {
			reconciled.Status = "failed"
			reconciled.TransitionToken = ""
			if reconciled.CompletedAt == nil {
				reconciled.CompletedAt = &now
			}
		}
		reconciled.UpdatedAt = now
		if err := tr.persistExecutionPlanRunDurableWithTerm(reconciled, leaseTerm); err != nil {
			return executionPlanPersistenceError("persist parallel execution-plan entries waiting for admission", err)
		}
		*run = *reconciled
	}
	if hasPending {
		if err := tr.promotePendingTestsWithTerm(leaseTerm); err != nil {
			return err
		}
	}
	if retryAdmission {
		retryErr := grantUnavailableErr
		if len(deferred) > 0 {
			retryErr = deferred[0].err
		}
		return errors.Join(fmt.Errorf("admit materialized parallel execution-plan tests: %w", retryErr), notLoaded)
	}
	return notLoaded
}

// executionPlanRunHasFailedEntry reports whether any entry of run failed.
func executionPlanRunHasFailedEntry(run *storage.ExecutionPlanRun) bool {
	for _, entry := range run.Entries {
		if entry.Status == "failed" {
			return true
		}
	}
	return false
}

// acceptedExecutionPlanRunResult answers a start or materialization whose run
// goes on without it (recovery or a retry drives it from here): the run as
// stored, or fallback when it cannot be read.
func (tr *TestRunner) acceptedExecutionPlanRunResult(runID string, fallback *storage.ExecutionPlanRun) *ExecutionPlanMaterializeResult {
	if tr.execPlanRunStore != nil {
		if run, err := tr.execPlanRunStore.GetExecutionPlanRun(runID); err == nil && run != nil {
			return executionPlanMaterializeResultFromRun(run)
		}
	}
	return executionPlanMaterializeResultFromRun(fallback)
}

// executionPlanRunRollingBackError is the error a materialization answers
// with when the run of its id already exists and is being rolled back (a
// running parallel anchor whose materialization was abandoned, marked durably
// or in this process): nothing of that run executes, so it is not answered as
// accepted.
func (tr *TestRunner) executionPlanRunRollingBackError(run *storage.ExecutionPlanRun) error {
	if run == nil || run.RunMode != "parallel" || run.Status != "running" {
		return nil
	}
	if run.TransitionToken != abandonedParallelMaterializationTransitionToken && !tr.parallelMaterializationAbandoned(run.ID) {
		return nil
	}
	return fmt.Errorf("execution-plan run %s is being rolled back: the request that started it failed", run.ID)
}

// executionPlanRunHasCreatedEntry reports whether any entry of run has a test
// its materialization handed to the queue.
func executionPlanRunHasCreatedEntry(run *storage.ExecutionPlanRun) bool {
	for _, entry := range run.Entries {
		if entry.Status == "created" && strings.TrimSpace(entry.TestID) != "" {
			return true
		}
	}
	return false
}

// executionPlanTestRowState is the durable state of a plan test that is not
// loaded in memory.
type executionPlanTestRowState int

const (
	// executionPlanTestRowAwaitsStart: the row is QUEUED or PENDING (or could
	// not be read): there may still be something to admit.
	executionPlanTestRowAwaitsStart executionPlanTestRowState = iota
	// executionPlanTestRowDeleted: there is no row.
	executionPlanTestRowDeleted
	// executionPlanTestRowStarted: the row has started or ended.
	executionPlanTestRowStarted
)

// executionPlanTestRow reads the durable state of a plan test that is not
// loaded. With no test store it is assumed to wait (the caller retries).
func (tr *TestRunner) executionPlanTestRow(testID string) (executionPlanTestRowState, error) {
	if tr == nil || tr.testStore == nil {
		return executionPlanTestRowAwaitsStart, nil
	}
	record, err := tr.testStore.GetTest(testID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && record == nil) {
		return executionPlanTestRowDeleted, nil
	}
	if err != nil {
		return executionPlanTestRowAwaitsStart, err
	}
	if record.Status == "QUEUED" || record.Status == "PENDING" {
		return executionPlanTestRowAwaitsStart, nil
	}
	return executionPlanTestRowStarted, nil
}

func (tr *TestRunner) executionPlanApprovalRunIDAwaitingAnchor(plan *storage.ExecutionPlan) (string, error) {
	if tr == nil || plan == nil || tr.execPlanScheduleStore == nil || tr.execPlanRunStore == nil {
		return "", nil
	}
	contentHash := tr.executionPlanApprovalContentHash(plan)
	approvals, err := tr.execPlanScheduleStore.ListExecutionPlanApprovals(plan.ID)
	if err != nil {
		return "", err
	}
	for _, approval := range approvals {
		if approval == nil || approval.Status != "approved" || approval.PlanContentHash != contentHash {
			continue
		}
		runID := strings.TrimSpace(approval.RunID)
		// Legacy claim-* values were not final run identities and cannot be safely
		// resumed. New claims always carry the final exec-plan-run-* ID.
		if !strings.HasPrefix(runID, "exec-plan-run-") {
			continue
		}
		run, loadErr := tr.execPlanRunStore.GetExecutionPlanRun(runID)
		if loadErr != nil && !errors.Is(loadErr, sql.ErrNoRows) {
			return "", loadErr
		}
		if run == nil || errors.Is(loadErr, sql.ErrNoRows) {
			return runID, nil
		}
	}
	return "", nil
}

func executionPlanMaterializeResultFromRun(run *storage.ExecutionPlanRun) *ExecutionPlanMaterializeResult {
	if run == nil {
		return nil
	}
	result := &ExecutionPlanMaterializeResult{RunID: run.ID, Status: run.Status, RunMode: run.RunMode}
	result.Results = make([]executionPlanRunResult, 0, len(run.Entries))
	for _, entry := range run.Entries {
		result.Results = append(result.Results, executionPlanRunResult{
			Order: entry.Order, ScenarioID: entry.ScenarioID, TestID: entry.TestID,
			Status: entry.Status, Detail: entry.Detail,
		})
		// A pending entry of a run still being finished carries its
		// deterministic test id before that test is created (or handed off).
		if entry.TestID != "" && entry.Status != "pending" {
			result.Created++
		}
		if entry.Status == "failed" {
			result.Failed++
		}
	}
	return result
}

func approvalID(a *storage.ExecutionPlanApproval) string {
	if a == nil {
		return ""
	}
	return a.ID
}

// consumeExecutionPlanApproval refreshes the approval audit record after a run
// whose final ID was already atomically claimed before its anchor was created.
func (tr *TestRunner) consumeExecutionPlanApproval(approval *storage.ExecutionPlanApproval, runID string) {
	leaseTerm, err := tr.captureExecutionLeaseTerm()
	if err != nil {
		return
	}
	tr.consumeExecutionPlanApprovalWithTerm(approval, runID, leaseTerm)
}

func (tr *TestRunner) consumeExecutionPlanApprovalWithTerm(approval *storage.ExecutionPlanApproval, runID string, leaseTerm executionLeaseTerm) {
	if approval == nil || runID == "" || tr.execPlanScheduleStore == nil {
		return
	}
	approval.RunID = runID
	approval.UpdatedAt = time.Now().UTC()
	if err := tr.saveExecutionPlanApprovalWithTerm(approval, leaseTerm); err != nil {
		slog.Error("failed to attach execution-plan run to approval", "approval_id", approval.ID, "run_id", runID, "error", err)
	}
}

func (s *Server) handleMaterializeAndRunExecutionPlan(w http.ResponseWriter, r *http.Request) {
	// Running an execution plan mutates execution state (persists plan-run
	// records, creates/starts tests, broadcasts lifecycle events). On an HA
	// follower it must return 503 like every other execution-mutating handler,
	// rather than persisting a junk run and emitting misleading WebSocket events.
	if !s.requirePrimaryExecutionLeader(w) {
		return
	}
	service := s.executionPlanDomainService()
	if !service.StorageConfigured() {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	plan, ok := s.loadExecutionPlan(w, r)
	if !ok {
		return
	}
	actorType, actorSubject, actorDisplayName := s.resolveAuditActor(r)
	attribSubject := ""
	if actorType == "user" || actorType == "service_account" {
		attribSubject = actorSubject
	}

	result, err := service.MaterializeAndRun(plan, attribSubject, actorDisplayName, testCreationActor{
		Type: actorType, Subject: actorSubject, DisplayName: actorDisplayName,
	})
	if err != nil {
		if errors.Is(err, errNotExecutionLeader) {
			writeNotExecutionLeader(w, "", err)
			return
		}
		if errors.Is(err, errPrimarySlotRequired) {
			writeOwnerSlotMismatchConflict(w, err.Error())
			return
		}
		if errors.Is(err, errExecutionPlanRunPersistence) {
			writeError(w, http.StatusServiceUnavailable, "execution-plan run persistence is temporarily unavailable")
			return
		}
		if errors.Is(err, errServiceAccountRuntimeSecretWrite) || errors.Is(err, errUnattributedRuntimeSecretWrite) {
			s.recordAuditEvent(r, "execution_plan.run", "failure", "execution_plan", plan.ID, plan.ProjectID, map[string]any{
				"reason": "secret_write_denied", "actor": actorDisplayName,
			})
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if result.Overlap != nil {
		s.recordAuditEvent(r, "execution_plan.run", "blocked", "execution_plan", plan.ID, plan.ProjectID, map[string]any{
			"reason": "plan_running", "active_run_id": result.Overlap.ActiveRunID, "overlap_policy": result.Overlap.Policy, "actor": actorDisplayName,
		})
		writeJSON(w, http.StatusConflict, map[string]any{
			"execution_plan_id": plan.ID,
			"status":            "plan_running",
			"reason":            "plan_running",
			"error":             result.Overlap.Message,
			"overlap":           result.Overlap,
		})
		return
	}
	if result.Blocked {
		s.recordAuditEvent(r, "execution_plan.run", "blocked", "execution_plan", plan.ID, plan.ProjectID, map[string]any{
			"reason": "approval_required", "approval_id": approvalID(result.Approval), "actor": actorDisplayName,
		})
		writeJSON(w, http.StatusConflict, map[string]any{
			"execution_plan_id": plan.ID,
			"status":            "blocked",
			"reason":            "approval_required",
			"approval":          result.Approval,
		})
		return
	}
	s.recordAuditEvent(r, "execution_plan.run", "success", "execution_plan", plan.ID, plan.ProjectID, map[string]any{
		"run_mode": result.RunMode, "run_id": result.RunID, "status": result.Status, "created": result.Created, "failed": result.Failed, "actor": actorDisplayName,
	})
	response := map[string]any{
		"execution_plan_id": plan.ID,
		"run_mode":          result.RunMode,
		"run_id":            result.RunID,
		"status":            result.Status,
		"results":           result.Results,
		"materialized_at":   time.Now().UTC(),
	}
	if result.RunMode == "parallel" {
		response["created_count"] = result.Created
		response["failed_count"] = result.Failed
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) handleListExecutionPlanRuns(w http.ResponseWriter, r *http.Request) {
	service := s.executionPlanDomainService()
	limit, offset := parseLimitOffsetQuery(r, defaultExecutionPlanListLimit)
	if !service.StorageConfigured() {
		writeJSON(w, http.StatusOK, map[string]any{"runs": []*storage.ExecutionPlanRun{}, "count": 0, "limit": limit, "offset": offset})
		return
	}
	runs, err := service.ListRuns(r.PathValue("id"), limit, offset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	views := service.RunViews(runs)
	writeJSON(w, http.StatusOK, map[string]any{"runs": views, "count": len(views), "limit": limit, "offset": offset})
}

// handleStopExecutionPlanRun stops a plan run: entries not started yet are
// skipped and the runs it started are stopped.
func (s *Server) handleStopExecutionPlanRun(w http.ResponseWriter, r *http.Request) {
	if !s.requirePrimaryExecutionLeader(w) {
		return
	}
	service := s.executionPlanDomainService()
	if !service.StorageConfigured() {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	plan, ok := s.loadExecutionPlan(w, r)
	if !ok {
		return
	}
	actorType, actorSubject, actorDisplayName := s.resolveAuditActor(r)
	runID := r.PathValue("runId")
	view, err := service.StopRun(plan.ID, runID, testCreationActor{Type: actorType, Subject: actorSubject, DisplayName: actorDisplayName})
	switch {
	case errors.Is(err, errNotExecutionLeader):
		writeNotExecutionLeader(w, "", err)
		return
	case errors.Is(err, errPrimarySlotRequired):
		writeOwnerSlotMismatchConflict(w, err.Error())
		return
	case errors.Is(err, errExecutionPlanRunNotFound), errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, "execution plan run not found")
		return
	case errors.Is(err, errExecutionPlanRunNotActive):
		writeError(w, http.StatusConflict, "this plan run has already finished")
		return
	case errors.Is(err, errExecutionPlanRunPersistence):
		writeError(w, http.StatusServiceUnavailable, "execution-plan run persistence is temporarily unavailable")
		return
	case err != nil && view == nil:
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	outcome := "success"
	if err != nil {
		outcome = "partial"
	}
	s.recordAuditEvent(r, "execution_plan.run.stop", outcome, "execution_plan", plan.ID, plan.ProjectID, map[string]any{"run_id": runID, "actor": actorDisplayName})
	response := map[string]any{"run": view, "stop_requested": true}
	if err != nil {
		response["error"] = err.Error()
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) handleGetExecutionPlanRun(w http.ResponseWriter, r *http.Request) {
	service := s.executionPlanDomainService()
	if !service.StorageConfigured() {
		writeError(w, http.StatusServiceUnavailable, "storage is not configured")
		return
	}
	run, err := service.GetRun(r.PathValue("runId"))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "execution plan run not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load execution plan run")
		return
	}
	// Confine the run to the plan in the path so the project-scoped auth holds.
	if run.PlanID != r.PathValue("id") {
		writeError(w, http.StatusNotFound, "execution plan run not found")
		return
	}
	// Keep the historical operation-specific OpenAPI response placeholder for
	// this storage-owned transport; the view adds each entry's live state.
	writeJSON(w, http.StatusOK, any(service.RunView(run)))
}

func executionEntryLabel(entry storage.ExecutionPlanEntry) string {
	if strings.TrimSpace(entry.ScenarioName) != "" {
		return entry.ScenarioName
	}
	return entry.ScenarioID
}

func (s *Server) loadExecutionPlan(w http.ResponseWriter, r *http.Request) (*storage.ExecutionPlan, bool) {
	plan, err := s.executionPlanDomainService().Get(r.PathValue("id"))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "execution plan not found")
			return nil, false
		}
		writeError(w, http.StatusInternalServerError, "failed to load execution plan")
		return nil, false
	}
	return plan, true
}
