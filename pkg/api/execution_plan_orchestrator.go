package api

// Sequential execution-plan orchestration. A "sequential" execution plan run is
// dependency-gated: the first enabled entry is created+started, and each
// subsequent entry is created+started only after the previous entry's run
// reaches a terminal state (COMPLETE/FAILED/ABORTED), honoring each entry's
// FailurePolicy (halt stops the sequence, skip continues). Live state is held in
// memory on the TestRunner (consistent with tr.tests) and the plan-run row is
// persisted at every transition, including an immutable entry-policy snapshot,
// so an in-flight sequence can be rehydrated after restart or HA takeover.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jasonczech/apexload/pkg/storage"
)

var errExecutionPlanRunPersistence = errors.New("execution-plan run persistence failed")
var errExecutionPlanRunConflict = errors.New("execution-plan run revision conflict")
var errExecutionPlanRunCommitUnknown = errors.New("execution-plan run commit outcome is unknown")

func executionPlanPersistenceError(action string, err error) error {
	return fmt.Errorf("%w: %s: %w", errExecutionPlanRunPersistence, action, err)
}

// executionPlanRunPersistence persists plan-run progress snapshots.
type executionPlanRunPersistence interface {
	SaveExecutionPlanRun(run *storage.ExecutionPlanRun) error
	GetExecutionPlanRun(id string) (*storage.ExecutionPlanRun, error)
	ListExecutionPlanRuns(planID string, limit int, offset int) ([]*storage.ExecutionPlanRun, error)
}

type atomicExecutionPlanRunPersistence interface {
	CreateExecutionPlanRunIfAbsent(run *storage.ExecutionPlanRun) (bool, error)
	CompareAndSwapExecutionPlanRun(run *storage.ExecutionPlanRun, expectedRevision int64) (bool, error)
}

// executionPlanSchedulePersistence is the slice of storage.Store the
// execution-plan scheduler + CRUD use: load plans to materialize, persist
// schedules and their occurrences.
type executionPlanSchedulePersistence interface {
	GetExecutionPlan(id string) (*storage.ExecutionPlan, error)
	SaveExecutionPlanSchedule(schedule *storage.ExecutionPlanSchedule) error
	GetExecutionPlanSchedule(id string) (*storage.ExecutionPlanSchedule, error)
	ListExecutionPlanSchedules(planID string) ([]*storage.ExecutionPlanSchedule, error)
	ListAllExecutionPlanSchedules() ([]*storage.ExecutionPlanSchedule, error)
	DeleteExecutionPlanSchedule(id string) error
	CreateExecutionPlanScheduleOccurrenceIfAbsent(occurrence *storage.ExecutionPlanScheduleOccurrence) (bool, error)
	SaveExecutionPlanScheduleOccurrence(occurrence *storage.ExecutionPlanScheduleOccurrence) error
	GetExecutionPlanScheduleOccurrenceByScheduleAndPlannedAt(scheduleID string, plannedAt time.Time) (*storage.ExecutionPlanScheduleOccurrence, error)
	ListExecutionPlanScheduleOccurrences(scheduleID string) ([]*storage.ExecutionPlanScheduleOccurrence, error)
	SaveExecutionPlanApproval(approval *storage.ExecutionPlanApproval) error
	GetExecutionPlanApproval(id string) (*storage.ExecutionPlanApproval, error)
	ListExecutionPlanApprovals(planID string) ([]*storage.ExecutionPlanApproval, error)
	ClaimExecutionPlanApproval(id, runID string, updatedAt time.Time) (bool, error)
	UpdateExecutionPlanApprovalResolution(id, toStatus, resolvedBy, reason string, resolvedAt time.Time) (bool, error)
}

// seqPlanRunState is the in-memory orchestration state for one sequential plan
// run. Guarded by TestRunner.seqMu — never tr.mu, because advancing calls
// CreateTest/StartTest which take tr.mu, so seqMu is always released first.
type seqPlanRunState struct {
	runID         string
	planName      string
	projectID     string
	timeslot      *string                         // plan-level fallback timeslot
	timeslotUsed  bool                            // plan-level timeslot is bound to at most one entry
	entries       []storage.ExecutionPlanEntry    // enabled, sorted snapshot
	statuses      []storage.ExecutionPlanRunEntry // parallel to entries
	cursor        int                             // index of the active entry; -1 before start
	planID        string
	status        string
	revision      int64
	createdAt     time.Time
	attribSubject string
	attribName    string
	creationActor testCreationActor
	approval      *storage.ExecutionPlanApproval
	leaseTerm     executionLeaseTerm
	rehydrated    bool // restored from durable storage rather than materialized in this process
	recovering    bool // one recovery/resume action is currently claimed
	// stopDetail is set once Stop plan has been asked for: no further entry
	// starts, and the run ends halted when its running entry ends.
	stopDetail        string
	pendingTransition *storage.ExecutionPlanRun
}

func sameExecutionPlanTransitionIntent(a, b *storage.ExecutionPlanRun) bool {
	if a == nil || b == nil || a.Revision != b.Revision || a.Status != b.Status || len(a.Entries) != len(b.Entries) {
		return false
	}
	aEntries, aErr := json.Marshal(a.Entries)
	bEntries, bErr := json.Marshal(b.Entries)
	return aErr == nil && bErr == nil && string(aEntries) == string(bEntries)
}

func cloneExecutionPlanRunForTransitionRetry(src *storage.ExecutionPlanRun) *storage.ExecutionPlanRun {
	if src == nil {
		return nil
	}
	cp := *src
	cp.Entries = append([]storage.ExecutionPlanRunEntry(nil), src.Entries...)
	cp.CompletedAt = cloneTimePtr(src.CompletedAt)
	return &cp
}

func (st *seqPlanRunState) nextTransitionStorageRun() *storage.ExecutionPlanRun {
	next := st.toStorageRun()
	if st.pendingTransition != nil && sameExecutionPlanTransitionIntent(st.pendingTransition, next) {
		return cloneExecutionPlanRunForTransitionRetry(st.pendingTransition)
	}
	return next
}

func (st *seqPlanRunState) recordDurableOutcome(run *storage.ExecutionPlanRun, err error) {
	if err == nil {
		st.pendingTransition = nil
		return
	}
	if errors.Is(err, errExecutionPlanRunCommitUnknown) {
		st.pendingTransition = cloneExecutionPlanRunForTransitionRetry(run)
		return
	}
	st.pendingTransition = nil
}

func (st *seqPlanRunState) toStorageRun() *storage.ExecutionPlanRun {
	run := &storage.ExecutionPlanRun{
		ID:        st.runID,
		PlanID:    st.planID,
		ProjectID: st.projectID,
		RunMode:   "sequential",
		Status:    st.status,
		Entries:   append([]storage.ExecutionPlanRunEntry(nil), st.statuses...),
		Revision:  st.revision,
		CreatedAt: st.createdAt,
		UpdatedAt: atMicrosecond(time.Now().UTC()),
	}
	switch st.status {
	case "completed", "halted", "failed":
		t := run.UpdatedAt
		run.CompletedAt = &t
	}
	return run
}

// enabledSortedEntries returns the plan's enabled entries in Order.
func enabledSortedEntries(entries []storage.ExecutionPlanEntry) []storage.ExecutionPlanEntry {
	out := make([]storage.ExecutionPlanEntry, 0, len(entries))
	for _, e := range entries {
		if e.IsEnabled() {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Order < out[j].Order })
	return out
}

// buildPlanEntryCreateRequest maps a plan entry to a test-create request, applying
// per-entry runtime overrides (layered over the scenario's root runtime row), data-pool overrides (each replacing the scenario's
// binding for the same alias; the scenario's other bindings stay), and an
// optional timeslot (entry-level, else the plan-level fallback). Shared by both the
// sequential orchestrator and the parallel materialize path.
func buildPlanEntryCreateRequest(planName, projectID string, planTimeslot *string, entry storage.ExecutionPlanEntry, actors ...testCreationActor) (CreateTestRequest, error) {
	req := CreateTestRequest{
		Name:       strings.TrimSpace(planName + " / " + executionEntryLabel(entry)),
		ScenarioID: entry.ScenarioID,
		ProjectID:  projectID,
	}
	overrides, dropped, err := executionPlanEntryRuntimeSettings(entry)
	if err != nil {
		return CreateTestRequest{}, err
	}
	if len(dropped) > 0 {
		slog.Warn("execution plan entry runtime overrides were saved without the schema marker; settings that marker introduced are not applied (save the plan again to apply them)",
			"plan", planName, "scenario", entry.ScenarioID, "entry_order", entry.Order, "dropped", strings.Join(dropped, ", "))
	}
	if overrides != nil {
		req.RuntimeSettings = overrides
		req.runtimeLayersOverScenario = true
	}
	// Whether the row or the scenario supplies the run's root settings, a
	// plan run keeps plain usernames literal; its restore (linked to the
	// plan) reads them the same way.
	req.planEntryRuntimeSettings = true
	if len(entry.DataPools) > 0 {
		req.DataPools = append([]storage.ScenarioDataPoolBinding(nil), entry.DataPools...)
		// Plan entries are durable snapshots. Older rows may carry access-mode
		// labels that always degraded to read-only at execution; the build boundary
		// canonicalizes those legacy labels while plan create/update rejects them.
		req.allowLegacyDataPoolModes = true
	}
	if len(entry.ParameterOverrides) > 0 {
		req.planEntryParameterOverrides = cloneGroupParameterOverrides(entry.ParameterOverrides)
	}
	if ts := firstNonEmpty(trimPtr(entry.TimeslotID), trimPtr(planTimeslot)); ts != "" {
		req.TimeslotID = &ts
	}
	if len(actors) > 0 {
		req.creationActor = normalizeTestCreationActor(actors[0])
	}
	return req, nil
}

// executionPlanEntryRuntimeSettings decodes an entry's runtime row, which
// layers over the scenario's runtime defaults (a partial row per listed path,
// a v1 row per whole section). A row that sets nothing ({} or null) is no
// override at all. dropped is prepareExecutionPlanEntryRuntimeOverrides'.
func executionPlanEntryRuntimeSettings(entry storage.ExecutionPlanEntry) (overrides *RuntimeSettingsOverride, dropped []string, err error) {
	if len(entry.RuntimeOverrides) == 0 {
		return nil, nil, nil
	}
	if err := json.Unmarshal(entry.RuntimeOverrides, &overrides); err != nil {
		return nil, nil, fmt.Errorf("decode runtime overrides for scenario %s: %w", entry.ScenarioID, err)
	}
	if dropped, err = prepareExecutionPlanEntryRuntimeOverrides(overrides, entry.RuntimeOverridesSchema); err != nil {
		return nil, nil, fmt.Errorf("runtime overrides for scenario %s: %w", entry.ScenarioID, err)
	}
	if runtimeSettingsOverrideEmpty(overrides) {
		return nil, dropped, nil
	}
	return overrides, dropped, nil
}

func trimPtr(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

func executionPlanRunEntrySnapshot(entry storage.ExecutionPlanEntry, runName, attribSubject, attribName string, effectiveTimeslot *string, approval *storage.ExecutionPlanApproval, actors ...testCreationActor) storage.ExecutionPlanRunEntry {
	actor := executionPlanCreationActor(attribSubject, attribName, actors...)
	return storage.ExecutionPlanRunEntry{
		Order:              entry.Order,
		ScenarioID:         entry.ScenarioID,
		ScenarioName:       entry.ScenarioName,
		Status:             "pending",
		FailurePolicy:      entry.FailurePolicy,
		RuntimeOverrides:   append(json.RawMessage(nil), entry.RuntimeOverrides...),
		DataPools:          append([]storage.ScenarioDataPoolBinding(nil), entry.DataPools...),
		ParameterOverrides: cloneGroupParameterOverrides(entry.ParameterOverrides),
		TimeslotID:         cloneStringPtr(effectiveTimeslot),
		// The snapshot keeps the schema the row was written under, so a
		// resumed run reads it the same way.
		RuntimeOverridesSchema: entry.RuntimeOverridesSchema,
		RunName:                runName,
		AttribSubject:          strings.TrimSpace(attribSubject),
		AttribName:             strings.TrimSpace(attribName),
		ActorType:              actor.Type,
		ActorSubject:           actor.Subject,
		ActorDisplayName:       actor.DisplayName,
		ActivityInitiatedBy:    actor.InitiatedBy,
		ApprovalID:             approvalID(approval),
	}
}

func executionPlanCreationActor(attribSubject, attribName string, actors ...testCreationActor) testCreationActor {
	if len(actors) > 0 {
		return normalizeTestCreationActor(actors[0])
	}
	// Attribution text alone cannot distinguish a user from a service account.
	// Callers that may project plaintext credentials must supply the authenticated
	// actor explicitly; omitted provenance remains usable for non-secret runs.
	return normalizeTestCreationActor(testCreationActor{
		Type:        "legacy",
		Subject:     firstNonEmpty(attribSubject, "controller:execution-plan-unattributed"),
		DisplayName: attribName,
	})
}

func executionPlanRunEntryCreationActor(entry storage.ExecutionPlanRunEntry) testCreationActor {
	if strings.TrimSpace(entry.ActorType) != "" || strings.TrimSpace(entry.ActorSubject) != "" {
		return normalizeTestCreationActor(testCreationActor{
			Type:        entry.ActorType,
			Subject:     entry.ActorSubject,
			DisplayName: entry.ActorDisplayName,
			InitiatedBy: entry.ActivityInitiatedBy,
		})
	}
	// A legacy row cannot prove whether its attribution subject was a user or a
	// service account. Preserve the subject for diagnostics but mark the authority
	// unknown so later entries cannot inherit system-level secret-write power.
	return normalizeTestCreationActor(testCreationActor{
		Type:        "legacy",
		Subject:     firstNonEmpty(entry.AttribSubject, "controller:execution-plan-legacy"),
		DisplayName: entry.AttribName,
	})
}

// preflightExecutionPlanRuntimeSecretAuthority rejects a run whose actor lacks
// project-secret write authority before approval claims, run anchors, provider
// calls, or test side effects. The
// create boundary enforces the same rule again, so a concurrent scenario change
// still fails closed after this early authorization check.
func (tr *TestRunner) preflightExecutionPlanRuntimeSecretAuthority(plan *storage.ExecutionPlan, runName, runID string, actor testCreationActor) error {
	actor = normalizeTestCreationActor(actor)
	actorErr := runtimeSecretWriteActorError(actor)
	if actorErr == nil || plan == nil {
		return nil
	}
	entries := enabledSortedEntries(plan.Entries)
	planTimeslotUsed := false
	for index, entry := range entries {
		var planTimeslot *string
		if trimPtr(entry.TimeslotID) == "" && !planTimeslotUsed && trimPtr(plan.TimeslotID) != "" {
			planTimeslot = plan.TimeslotID
			planTimeslotUsed = true
		}
		req, err := buildPlanEntryCreateRequest(runName, plan.ProjectID, planTimeslot, entry, actor)
		if err != nil {
			// Preserve the materializer's existing validation/governance ordering.
			// The authoritative create boundary still enforces actor authority if a
			// malformed entry later reaches runtime-secret persistence.
			continue
		}
		// This secret preflight does not depend on the telemetry policy; the
		// entry's create judges it.
		req.skipTelemetryPolicyCheck = true
		preview, _, revision, err := tr.buildManagedTestFromSnapshot(req, executionPlanEntryTestID(runID, index, entry.Order), "DRAFT")
		if err != nil || !tr.managedTestBuildFenceCurrent(revision) {
			continue
		}
		for _, group := range preview.Groups {
			if len(group.runtimeSecretValues) > 0 {
				return fmt.Errorf("execution plan entry %d (%s) carries typed runtime credentials the run must store as project secrets: %w", index+1, executionEntryLabel(entry), actorErr)
			}
		}
	}
	return nil
}

func executionPlanEntryFromRunEntry(entry storage.ExecutionPlanRunEntry) storage.ExecutionPlanEntry {
	return storage.ExecutionPlanEntry{
		Order:                  entry.Order,
		ScenarioID:             entry.ScenarioID,
		ScenarioName:           entry.ScenarioName,
		RuntimeOverrides:       append(json.RawMessage(nil), entry.RuntimeOverrides...),
		RuntimeOverridesSchema: entry.RuntimeOverridesSchema,
		FailurePolicy:          entry.FailurePolicy,
		DataPools:              append([]storage.ScenarioDataPoolBinding(nil), entry.DataPools...),
		ParameterOverrides:     cloneGroupParameterOverrides(entry.ParameterOverrides),
		TimeslotID:             cloneStringPtr(entry.TimeslotID),
	}
}

func executionPlanEntryTestID(runID string, entryIndex, entryOrder int) string {
	seed := fmt.Sprintf("apexload:execution-plan-run:%s:entry:%d:order:%d", strings.TrimSpace(runID), entryIndex, entryOrder)
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(seed)).String()
}

func executionPlanEntryMaterializationKey(runID string, entryIndex, entryOrder int) string {
	seed := fmt.Sprintf("apexload:execution-plan-materialization:%s:entry:%d:order:%d", strings.TrimSpace(runID), entryIndex, entryOrder)
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(seed)).String()
}

// StartExecutionPlanRun launches a sequential execution plan as a gated run and
// returns the initial run snapshot. The plan's enabled entries are snapshotted so
// a mid-run edit to the plan does not change an in-flight run.
func (tr *TestRunner) StartExecutionPlanRun(plan *storage.ExecutionPlan, attribSubject, attribName string, approval ...*storage.ExecutionPlanApproval) (*storage.ExecutionPlanRun, error) {
	return tr.startExecutionPlanRun(plan, attribSubject, attribName, "", approval...)
}

func (tr *TestRunner) startExecutionPlanRun(plan *storage.ExecutionPlan, attribSubject, attribName, runNameOverride string, approval ...*storage.ExecutionPlanApproval) (*storage.ExecutionPlanRun, error) {
	return tr.startExecutionPlanRunWithID(plan, attribSubject, attribName, runNameOverride, "", approval...)
}

func (tr *TestRunner) startExecutionPlanRunWithID(plan *storage.ExecutionPlan, attribSubject, attribName, runNameOverride, runIDOverride string, approval ...*storage.ExecutionPlanApproval) (*storage.ExecutionPlanRun, error) {
	leaseTerm, err := tr.captureExecutionLeaseTerm()
	if err != nil {
		return nil, err
	}
	return tr.startExecutionPlanRunWithIDAndTerm(plan, attribSubject, attribName, runNameOverride, runIDOverride, leaseTerm, approval...)
}

func (tr *TestRunner) startExecutionPlanRunWithIDAndTerm(plan *storage.ExecutionPlan, attribSubject, attribName, runNameOverride, runIDOverride string, leaseTerm executionLeaseTerm, approval ...*storage.ExecutionPlanApproval) (*storage.ExecutionPlanRun, error) {
	return tr.startExecutionPlanRunWithIDAndTermActor(plan, attribSubject, attribName, runNameOverride, runIDOverride, leaseTerm, executionPlanCreationActor(attribSubject, attribName), approval...)
}

func (tr *TestRunner) startExecutionPlanRunWithIDAndTermActor(plan *storage.ExecutionPlan, attribSubject, attribName, runNameOverride, runIDOverride string, leaseTerm executionLeaseTerm, actor testCreationActor, approval ...*storage.ExecutionPlanApproval) (*storage.ExecutionPlanRun, error) {
	if plan == nil {
		return nil, fmt.Errorf("execution plan is required")
	}
	if !tr.executionLeaseTermCurrent(leaseTerm) {
		return nil, errNotExecutionLeader
	}
	runName := strings.TrimSpace(runNameOverride)
	if runName == "" {
		runName = strings.TrimSpace(plan.Name)
	}
	enabled := enabledSortedEntries(plan.Entries)
	now := time.Now().UTC()
	statuses := make([]storage.ExecutionPlanRunEntry, len(enabled))
	var runApproval *storage.ExecutionPlanApproval
	if len(approval) > 0 {
		runApproval = approval[0]
	}
	planTimeslotUsed := false
	applicationID, releaseID := executionPlanReleaseContext(plan, nil)
	for i, e := range enabled {
		effectiveTimeslot := e.TimeslotID
		if trimPtr(effectiveTimeslot) == "" && !planTimeslotUsed && trimPtr(plan.TimeslotID) != "" {
			effectiveTimeslot = plan.TimeslotID
			planTimeslotUsed = true
		}
		statuses[i] = executionPlanRunEntrySnapshot(e, runName, attribSubject, attribName, effectiveTimeslot, runApproval, actor)
		statuses[i].PlanName = strings.TrimSpace(plan.Name)
		statuses[i].ApplicationID, statuses[i].ReleaseID = applicationID, releaseID
	}
	runID := strings.TrimSpace(runIDOverride)
	if runID == "" {
		runID = "exec-plan-run-" + uuid.New().String()
	} else if tr.execPlanRunStore != nil {
		existing, err := tr.execPlanRunStore.GetExecutionPlanRun(runID)
		switch {
		case err == nil && existing != nil:
			if existing.PlanID != plan.ID || normalizeProjectID(existing.ProjectID) != normalizeProjectID(plan.ProjectID) || existing.RunMode != "sequential" {
				return nil, fmt.Errorf("execution-plan run id %q is already used by another materialization", runID)
			}
			return existing, nil
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return nil, executionPlanPersistenceError("check preassigned execution-plan run id", err)
		}
	}
	for i := range statuses {
		statuses[i].MaterializationKey = executionPlanEntryMaterializationKey(runID, i, statuses[i].Order)
	}
	st := &seqPlanRunState{
		runID:         runID,
		planID:        plan.ID,
		planName:      runName,
		projectID:     normalizeProjectID(plan.ProjectID),
		timeslot:      plan.TimeslotID,
		entries:       enabled,
		statuses:      statuses,
		cursor:        -1,
		status:        "running",
		createdAt:     now,
		attribSubject: attribSubject,
		attribName:    attribName,
		creationActor: normalizeTestCreationActor(actor),
		leaseTerm:     leaseTerm,
	}
	st.approval = runApproval

	if len(enabled) == 0 {
		st.status = "completed"
		run := st.toStorageRun()
		created, err := tr.createExecutionPlanRunDurableWithTerm(run, leaseTerm)
		if err != nil {
			return nil, executionPlanPersistenceError("persist completed execution-plan run", err)
		}
		if !created {
			return tr.loadExistingExecutionPlanRun(runID, plan.ID, plan.ProjectID, "sequential")
		}
		st.revision = run.Revision
		return run, nil
	}

	// Until st is registered, the running anchor is this start's alone: a
	// recovery pass of this term must not rehydrate and launch it as well.
	releaseHold := tr.holdExecutionPlanRunMaterialization(runID, leaseTerm)
	defer releaseHold()
	initialRun := st.toStorageRun()
	created, err := tr.createExecutionPlanRunDurableWithTerm(initialRun, leaseTerm)
	if err != nil {
		persistErr := executionPlanPersistenceError("persist execution-plan run before launch", err)
		// The anchor may exist although its create failed (the reply was lost,
		// and so was the read that reconciles it), and recovery launches every
		// running sequential anchor. The error answer holds only once no run of
		// this id can execute: the run is closed (or a closed record stands in
		// for an anchor that never landed). Otherwise recovery launches the
		// run, so the start answers with it. When no row could be seen, the
		// run goes on only if the failed create may have committed unseen
		// (PostgreSQL); on SQLite no row exists and the start answers with
		// the error (answerUnseenExecutionPlanRun).
		switch tr.abandonExecutionPlanRunDurably(initialRun, leaseTerm) {
		case executionPlanRunAbandoned:
			return nil, persistErr
		case executionPlanRunUnseen:
			if unanchoredErr := tr.answerUnseenExecutionPlanRun(false, persistErr); unanchoredErr != nil {
				return nil, unanchoredErr
			}
		}
		releaseHold()
		tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
		return tr.acceptedSequentialExecutionPlanRun(runID, initialRun), nil
	}
	if !created {
		releaseHold()
		return tr.loadExistingExecutionPlanRun(runID, plan.ID, plan.ProjectID, "sequential")
	}
	st.revision = initialRun.Revision
	if hook := tr.sequentialPlanBeforeRegisterHook; hook != nil {
		hook(st.runID)
	}
	// From here the start answers with the run whenever the run will still
	// execute, and with an error only when it will not (the run was failed
	// durably, or is being failed by this term): the anchor is durable, and
	// recovery (of this term, or of whichever term holds the lease next)
	// resumes every running sequential anchor. A caller told the start failed
	// may start the plan again under a new run id, and both runs would run.
	if !tr.registerStartedSequentialPlanRun(st, leaseTerm) {
		// The term ended after the anchor was written (its writes are fenced,
		// so it must not own the run in memory; the next term's recovery lists
		// the durable anchor and takes the run over, or already has), or the
		// lease stayed unreadable. In the latter case the term may still be
		// current and nothing else comes back for the run: a recovery pass of
		// this term did, or will, skip it while it was held. Ask for one once
		// the hold is gone; it is a no-op if the term ended. Either way a
		// recovery pass launches the run, so the start returns it.
		releaseHold()
		tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
		return tr.acceptedSequentialExecutionPlanRun(runID, initialRun), nil
	}
	releaseHold()

	tr.broadcastExecutionPlanEvent("execution_plan_run_started", st.toStorageRun(), nil)
	if err := tr.launchNextPlanEntryWithTerm(st.runID, leaseTerm); err != nil {
		if errors.Is(err, errExecutionPlanRunCommitUnknown) {
			// The queued entry is deliberately retained while its CAS outcome is
			// reconciled in the background. Terminalizing or deleting it here could
			// destroy a transition that the database actually committed. The
			// advancement retry launches the entry, so the run executes.
			tr.enqueueExecutionPlanRunAdvanceRetryWithTerm(st.runID, leaseTerm)
			return tr.acceptedSequentialExecutionPlanRun(runID, initialRun), nil
		}
		var handoffErr errExecutionPlanRunRecoveryHandoff
		if errors.As(err, &handoffErr) {
			// The post-claim failure discarded in-memory state and handed the
			// durable running row off to background sequential recovery, which
			// will resume and drive the run.
			return tr.acceptedSequentialExecutionPlanRun(runID, initialRun), nil
		}
		if errors.Is(err, errNotExecutionLeader) {
			// The term ended, or the lease could not be read, part-way through
			// the launch. This term's state is dropped so that recovery, not
			// this start, owns the run: the next term's recovery resumes it
			// from the durable row, or (the term still current) the recovery
			// pass asked for here does, once the lease can be read. The run
			// executes, so the start returns it.
			tr.discardRehydratedSequentialPlanRun(st.runID, leaseTerm)
			tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
			return tr.acceptedSequentialExecutionPlanRun(runID, initialRun), nil
		}
		if reconcileErr := tr.failExecutionPlanRunDurablyWithTerm(st.runID, err.Error(), leaseTerm); reconcileErr != nil {
			if tr.executionLeaseTermEnded(leaseTerm) {
				// The run could not be failed before the term ended: the next
				// term's recovery resumes it, so it executes.
				return tr.acceptedSequentialExecutionPlanRun(runID, initialRun), nil
			}
			// The retry fails the run while this term may still be current
			// (a lease read that fails does not stop it). Only a term that
			// ends before it succeeds leaves the run to the next term's
			// recovery, which resumes it although this start failed.
			tr.enqueueFailedExecutionPlanRunRetryWithTerm(st.runID, err.Error(), leaseTerm)
			slog.Error("failed to durably terminalize execution-plan run after launch transition failure", "run_id", st.runID, "error", reconcileErr)
		}
		return nil, err
	}

	if tr.execPlanRunStore != nil {
		if latest, err := tr.execPlanRunStore.GetExecutionPlanRun(st.runID); err == nil && latest != nil {
			return latest, nil
		}
	}
	tr.seqMu.Lock()
	current, ok := tr.seqPlanRuns[st.runID]
	tr.seqMu.Unlock()
	if ok {
		return current.toStorageRun(), nil
	}
	return st.toStorageRun(), nil
}

// A sequential start that cannot read the lease to confirm its term at
// registration reads it again with a backoff from
// sequentialStartRegisterInitialDelay, doubling up to
// sequentialStartRegisterMaxDelay, for at most sequentialStartRegisterBudget
// in all: long enough for a SQLite busy lock or a brief PostgreSQL blip to
// pass, short enough for the start's request. A start that still cannot
// confirm it hands the run to recovery (and answers with it). A start or
// materialization about to answer with an error confirms its term the same
// way before it writes what makes that answer hold
// (abandonExecutionPlanRunDurably).
const (
	sequentialStartRegisterInitialDelay = 10 * time.Millisecond
	sequentialStartRegisterMaxDelay     = 250 * time.Millisecond
	sequentialStartRegisterBudget       = 1500 * time.Millisecond
)

// awaitExecutionLeaseTermState reads whether leaseTerm is current. A read that
// fails (or hangs) is not proof that the term ended, so it reads again with the
// registration backoff, for at most sequentialStartRegisterBudget in all, and
// reports known false if the lease stayed unreadable. Callers hold no lock
// across it (the per-plan start lock aside), and each read is bounded by what
// is left of the budget.
func (tr *TestRunner) awaitExecutionLeaseTermState(leaseTerm executionLeaseTerm) (current, known bool) {
	deadline := time.Now().Add(sequentialStartRegisterBudget)
	delay := sequentialStartRegisterInitialDelay
	for {
		current, known = tr.executionLeaseTermStateWithin(leaseTerm, max(time.Until(deadline), sequentialStartRegisterInitialDelay))
		if known {
			return current, true
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false, false
		}
		time.Sleep(min(delay, remaining))
		delay = min(delay*2, sequentialStartRegisterMaxDelay)
	}
}

// executionLeaseTermStateWithin is executionLeaseTermState bounded by timeout:
// a lease read still pending then counts as a read that failed. The read's
// goroutine finishes on its own (the store bounds it) and its answer is
// dropped.
func (tr *TestRunner) executionLeaseTermStateWithin(term executionLeaseTerm, timeout time.Duration) (current, known bool) {
	if tr == nil || !tr.durableExecutionFence {
		return tr.executionLeaseTermState(term)
	}
	type leaseTermState struct{ current, known bool }
	answer := make(chan leaseTermState, 1)
	go func() {
		current, known := tr.executionLeaseTermState(term)
		answer <- leaseTermState{current: current, known: known}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case state := <-answer:
		return state.current, state.known
	case <-timer.C:
		return false, !tr.executionLeaseTermLocallyCurrent(term)
	}
}

// executionPlanAbandonOutcome is what abandonExecutionPlanRunDurably found.
type executionPlanAbandonOutcome int

const (
	// executionPlanRunAbandoned: no run of the anchor's id executes; the
	// error answer holds.
	executionPlanRunAbandoned executionPlanAbandonOutcome = iota
	// executionPlanRunGoesOn: a row of the run was seen that recovery
	// continues (or may: the write that would stop it failed).
	executionPlanRunGoesOn
	// executionPlanRunUnseen: no row could be read and none written. The run
	// exists only if a create of it committed unseen (its reply lost), which
	// the caller judges (executionPlanRunWritesCanCommitUnseen).
	executionPlanRunUnseen
)

// errExecutionPlanRunNotAnchored marks a start's or materialization's error
// when no row of its run exists: the anchor's create failed where a failed
// write is known not to have committed. Nothing of the run was written, so a
// schedule occurrence stays materializing and is materialized again under
// the same run id.
var errExecutionPlanRunNotAnchored = errors.New("execution-plan run was not recorded")

// executionPlanRunNotAnchoredError is cause, also matching
// errExecutionPlanRunNotAnchored; its message is cause's.
type executionPlanRunNotAnchoredError struct{ cause error }

func (e executionPlanRunNotAnchoredError) Error() string { return e.cause.Error() }

func (e executionPlanRunNotAnchoredError) Unwrap() []error {
	return []error{errExecutionPlanRunNotAnchored, e.cause}
}

// executionPlanRunWritesCanCommitUnseen reports whether a run write that
// reported an error may still have committed: true for a networked database
// (PostgreSQL), whose reply can be lost after the commit, and false for
// SQLite, which is in process, so that a write that failed (disk full, read
// only, busy timeout) did not commit. A store that says neither is treated
// as networked.
func (tr *TestRunner) executionPlanRunWritesCanCommitUnseen() bool {
	if tr == nil || tr.execPlanRunStore == nil {
		return false
	}
	if reporter, ok := tr.execPlanRunStore.(interface{ executionPlanRunWritesCanCommitUnseen() bool }); ok {
		return reporter.executionPlanRunWritesCanCommitUnseen()
	}
	if provider, ok := tr.execPlanRunStore.(storage.BackendInfoProvider); ok {
		return provider.BackendInfo().Type != storage.StoreBackendSQLite
	}
	return true
}

// answerUnseenExecutionPlanRun decides the answer of a start or
// materialization whose run abandonExecutionPlanRunDurably could not see. The
// run goes on (nil: the caller answers with it) only if it may exist: its
// anchor was written (anchorWritten), or the anchor's failed create may have
// committed unseen. Otherwise no row of it exists and none will, and the
// caller answers with cause, marked errExecutionPlanRunNotAnchored.
func (tr *TestRunner) answerUnseenExecutionPlanRun(anchorWritten bool, cause error) error {
	if anchorWritten || tr.executionPlanRunWritesCanCommitUnseen() {
		return nil
	}
	return executionPlanRunNotAnchoredError{cause: cause}
}

// abandonExecutionPlanRunDurably is what a start or materialization that is
// about to answer with an error does first, so that the answer holds: no run
// of anchor's id may execute after it. It reports executionPlanRunAbandoned
// when that is now so. When it found a row that recovery (this term's, or
// the next term's) continues, a running anchor that carries no mark, it
// reports executionPlanRunGoesOn, and the caller answers with the run
// instead. When it could see no row at all it reports executionPlanRunUnseen
// (answerUnseenExecutionPlanRun decides).
//
// With the term confirmed current (awaitExecutionLeaseTermState) it writes:
//   - no row (the anchor's create failed and did not land): a closed record of
//     the run (abandonedExecutionPlanRunRecord) in its place, so an anchor
//     create still in flight can no longer land;
//   - a running parallel anchor: the abandonment marker
//     (abandonedParallelMaterializationTransitionToken), after which every
//     controller's recovery rolls the run back;
//   - the running sequential anchor this start wrote (nothing of it launched
//     yet): the run closed as abandonedExecutionPlanRunRecord.
//
// When the term cannot be confirmed (it ended, or the lease stayed
// unreadable) nothing can be written, and the answer holds only if what is
// stored already says so: no row, a running parallel anchor already marked,
// or a closed run that executed nothing. A create whose reply was lost and
// that is still in flight when the row is read is the one case this cannot
// see.
func (tr *TestRunner) abandonExecutionPlanRunDurably(anchor *storage.ExecutionPlanRun, leaseTerm executionLeaseTerm) executionPlanAbandonOutcome {
	if tr == nil || tr.execPlanRunStore == nil || anchor == nil {
		return executionPlanRunAbandoned
	}
	// decided is the outcome of a run that was seen.
	decided := func(willNotExecute bool) executionPlanAbandonOutcome {
		if willNotExecute {
			return executionPlanRunAbandoned
		}
		return executionPlanRunGoesOn
	}
	if current, _ := tr.awaitExecutionLeaseTermState(leaseTerm); !current {
		run, err := tr.execPlanRunStore.GetExecutionPlanRun(anchor.ID)
		switch {
		case errors.Is(err, sql.ErrNoRows) || (err == nil && run == nil):
			return executionPlanRunAbandoned
		case err != nil:
			return executionPlanRunUnseen
		}
		return decided(executionPlanRunWillNotExecute(run))
	}
	// seen: a row of the run was read, so a later failure leaves a run that
	// recovery continues.
	seen := false
	notDecided := func() executionPlanAbandonOutcome {
		if seen {
			return executionPlanRunGoesOn
		}
		return executionPlanRunUnseen
	}
	for attempt := 0; attempt < 3; attempt++ {
		run, err := tr.execPlanRunStore.GetExecutionPlanRun(anchor.ID)
		var marked *storage.ExecutionPlanRun
		switch {
		case errors.Is(err, sql.ErrNoRows) || (err == nil && run == nil):
			record := abandonedExecutionPlanRunRecord(anchor, atMicrosecond(time.Now().UTC()))
			record.Revision = 0
			created, createErr := tr.createExecutionPlanRunDurableWithTerm(record, leaseTerm)
			if createErr != nil {
				return notDecided()
			}
			if created {
				return executionPlanRunAbandoned
			}
			// The anchor's own create landed after all (a row of the run
			// stands where none was): decide from it.
			seen = true
			continue
		case err != nil:
			return notDecided()
		}
		seen = true
		switch {
		case run.Status != "running" || executionPlanRunWillNotExecute(run):
			return decided(executionPlanRunWillNotExecute(run))
		case run.RunMode == "parallel":
			marked = cloneExecutionPlanRunRecord(run)
			marked.TransitionToken = abandonedParallelMaterializationTransitionToken
			marked.UpdatedAt = atMicrosecond(time.Now().UTC())
		default:
			// Only the sequential anchor this start wrote, and only before
			// any entry of it was launched, is closed here.
			if run.TransitionToken != anchor.TransitionToken || executionPlanRunHasLaunchedEntry(run) {
				return executionPlanRunGoesOn
			}
			marked = abandonedExecutionPlanRunRecord(run, atMicrosecond(time.Now().UTC()))
		}
		err = tr.persistExecutionPlanRunDurableWithTerm(marked, leaseTerm)
		if err == nil {
			return executionPlanRunAbandoned
		}
		if !errors.Is(err, errExecutionPlanRunConflict) && !errors.Is(err, errExecutionPlanRunCommitUnknown) {
			return executionPlanRunGoesOn
		}
		// Lost to another writer, or the outcome is unknown: read again.
	}
	return notDecided()
}

// abandonedExecutionPlanRunDetail is the Detail of every entry of a run that a
// start or materialization abandoned before it could launch the run.
const abandonedExecutionPlanRunDetail = abandonedParallelMaterializationDetail

// abandonedExecutionPlanRunRecord is run closed as abandoned before anything
// of it executed: it ends failed, each open entry fails (parallel) or is
// skipped (sequential) with abandonedExecutionPlanRunDetail, and it carries
// the interrupted-materialization token, so a schedule occurrence for it is
// recorded failed and never replayed.
func abandonedExecutionPlanRunRecord(run *storage.ExecutionPlanRun, now time.Time) *storage.ExecutionPlanRun {
	closed := cloneExecutionPlanRunRecord(run)
	closed.Entries = cloneExecutionPlanRunEntries(run.Entries)
	for i := range closed.Entries {
		entry := &closed.Entries[i]
		if entry.Status == "skipped" {
			continue
		}
		if closed.RunMode == "parallel" {
			entry.Status = "failed"
		} else {
			entry.Status = "skipped"
		}
		entry.Detail = abandonedExecutionPlanRunDetail
	}
	closed.Status = "failed"
	closed.UpdatedAt = now
	closed.CompletedAt = &now
	closed.TransitionToken = interruptedParallelExecutionPlanTransitionToken
	return closed
}

// executionPlanRunWillNotExecute reports whether nothing more of run will
// execute: a running parallel anchor that carries the abandonment marker (any
// controller's recovery rolls it back), or a closed run none of whose
// entries' tests was launched or handed to the queue.
func executionPlanRunWillNotExecute(run *storage.ExecutionPlanRun) bool {
	if run == nil {
		return true
	}
	if run.Status == "running" {
		return run.RunMode == "parallel" && run.TransitionToken == abandonedParallelMaterializationTransitionToken
	}
	if run.RunMode == "parallel" {
		return !executionPlanRunHasCreatedEntry(run)
	}
	return !executionPlanRunHasLaunchedEntry(run)
}

// executionPlanRunHasLaunchedEntry reports whether a sequential run launched
// any entry: an entry carries its test once it was launched, and keeps it
// unless the entry was skipped.
func executionPlanRunHasLaunchedEntry(run *storage.ExecutionPlanRun) bool {
	for _, entry := range run.Entries {
		if strings.TrimSpace(entry.TestID) != "" && entry.Status != "skipped" && entry.Status != "pending" {
			return true
		}
	}
	return false
}

// acceptedSequentialExecutionPlanRun is the run a sequential start answers
// with when recovery or a retry drives the run from here: as stored, or
// fallback when it cannot be read.
func (tr *TestRunner) acceptedSequentialExecutionPlanRun(runID string, fallback *storage.ExecutionPlanRun) *storage.ExecutionPlanRun {
	if tr.execPlanRunStore != nil {
		if run, err := tr.execPlanRunStore.GetExecutionPlanRun(runID); err == nil && run != nil {
			return run
		}
	}
	return cloneExecutionPlanRunRecord(fallback)
}

// registerStartedSequentialPlanRun registers the in-memory state of a run a
// sequential start has just anchored under leaseTerm, or reports false when
// the start must not own the run: its term has ended, another term's state is
// already registered, or the lease stayed unreadable. A failed lease read is
// not proof the term ended, so it is read again with a bounded backoff first
// (awaitExecutionLeaseTermState). The lease is read without seqMu held, so a
// slow read never blocks the other plan runs' transitions; under the lock
// only the non-blocking local half of the term check is repeated.
func (tr *TestRunner) registerStartedSequentialPlanRun(st *seqPlanRunState, leaseTerm executionLeaseTerm) bool {
	otherTerm := func() bool {
		existing := tr.seqPlanRuns[st.runID]
		return existing != nil && existing.leaseTerm != leaseTerm
	}
	tr.seqMu.Lock()
	refused := otherTerm()
	tr.seqMu.Unlock()
	if refused {
		return false
	}
	if current, _ := tr.awaitExecutionLeaseTermState(leaseTerm); !current {
		return false
	}
	tr.seqMu.Lock()
	defer tr.seqMu.Unlock()
	if otherTerm() || !tr.executionLeaseTermLocallyCurrent(leaseTerm) {
		return false
	}
	if tr.seqPlanRuns == nil {
		tr.seqPlanRuns = make(map[string]*seqPlanRunState)
	}
	if tr.seqPlanByTest == nil {
		tr.seqPlanByTest = make(map[string]string)
	}
	tr.seqPlanRuns[st.runID] = st
	return true
}

func (tr *TestRunner) failExecutionPlanRunDurably(runID, detail string) error {
	leaseTerm, ok := tr.executionPlanRunLeaseTerm(runID)
	if !ok {
		return errNotExecutionLeader
	}
	return tr.failExecutionPlanRunDurablyWithTerm(runID, detail, leaseTerm)
}

func (tr *TestRunner) failExecutionPlanRunDurablyWithTerm(runID, detail string, leaseTerm executionLeaseTerm) error {
	tr.seqMu.Lock()
	st := tr.seqPlanRuns[runID]
	if st == nil {
		tr.seqMu.Unlock()
		return nil
	}
	if st.leaseTerm != leaseTerm {
		tr.seqMu.Unlock()
		return errNotExecutionLeader
	}
	tr.seqMu.Unlock()
	if termErr := tr.requireExecutionLeaseTermCurrent(leaseTerm); termErr != nil {
		return termErr
	}
	tr.seqMu.Lock()
	st = tr.seqPlanRuns[runID]
	if st == nil {
		tr.seqMu.Unlock()
		return nil
	}
	if st.leaseTerm != leaseTerm {
		tr.seqMu.Unlock()
		return errNotExecutionLeader
	}
	previousStatus := st.status
	previousEntries := append([]storage.ExecutionPlanRunEntry(nil), st.statuses...)
	createdTestIDs := make([]string, 0)
	st.status = "failed"
	for i := range st.statuses {
		if st.statuses[i].Status == "pending" || st.statuses[i].Status == "running" {
			st.statuses[i].Status = "skipped"
			st.statuses[i].Detail = "not launched because execution-plan transition persistence failed: " + detail
		}
		if st.statuses[i].TestID != "" {
			createdTestIDs = append(createdTestIDs, st.statuses[i].TestID)
			delete(tr.seqPlanByTest, st.statuses[i].TestID)
		}
	}
	run := st.nextTransitionStorageRun()
	err := tr.persistExecutionPlanRunDurableWithTerm(run, st.leaseTerm)
	st.recordDurableOutcome(run, err)
	if err != nil {
		st.status = previousStatus
		st.statuses = previousEntries
		for _, entry := range previousEntries {
			if entry.TestID != "" && entry.Status == "running" {
				tr.seqPlanByTest[entry.TestID] = runID
			}
		}
		tr.seqMu.Unlock()
		if errors.Is(err, errExecutionPlanRunConflict) {
			tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
			tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
			return errExecutionPlanRunRecoveryHandoff{err: err}
		}
		return executionPlanPersistenceError("persist failed execution-plan run after launch transition failure", err)
	}
	st.revision = run.Revision
	delete(tr.seqPlanRuns, runID)
	tr.seqMu.Unlock()
	for _, testID := range createdTestIDs {
		if _, err := tr.DeleteTestWithError(testID); err != nil {
			slog.Warn("failed to clean up test after execution-plan launch transition failure", "run_id", runID, "test_id", testID, "error", err)
		}
	}
	tr.broadcastExecutionPlanEvent("execution_plan_run_finished", run, nil)
	return nil
}

func (tr *TestRunner) enqueueFailedExecutionPlanRunRetry(runID, detail string) {
	leaseTerm, ok := tr.executionPlanRunLeaseTerm(runID)
	if !ok {
		return
	}
	tr.enqueueFailedExecutionPlanRunRetryWithTerm(runID, detail, leaseTerm)
}

// enqueueFailedExecutionPlanRunRetryWithTerm keeps failing runID durably after
// a start answered its caller that the run failed. Like the recovery retry it
// keeps going while the term may still be current (a lease read that fails
// does not stop it): until it succeeds, the run's row is still running and
// nothing else would fail it under this term.
func (tr *TestRunner) enqueueFailedExecutionPlanRunRetryWithTerm(runID, detail string, leaseTerm executionLeaseTerm) {
	if tr.executionLeaseTermEnded(leaseTerm) {
		return
	}
	key := "failed-run:" + runID
	if !tr.beginExecutionPlanRetry(key) {
		return
	}
	go func() {
		defer tr.endExecutionPlanRetry(key)
		delay := executionPlanRetryInitialDelay
		for tr.executionPlanRecoveryRetryAllowed(leaseTerm) {
			if !tr.waitExecutionPlanRecoveryRetry(delay, leaseTerm) {
				return
			}
			if err := tr.failExecutionPlanRunDurablyWithTerm(runID, detail, leaseTerm); err == nil {
				return
			} else {
				slog.Warn("failed execution-plan run terminalization retry failed", "run_id", runID, "error", err)
				if !durableBackgroundRetryable(err) {
					return
				}
			}
			delay = min(delay*2, executionPlanRetryMaxDelay)
		}
	}()
}

func (tr *TestRunner) enqueueExecutionPlanRunRecordRetry(run *storage.ExecutionPlanRun) {
	tr.enqueueExecutionPlanRunRecordRetryAfter(run, nil)
}

func (tr *TestRunner) enqueueExecutionPlanRunRecordRetryAfter(run *storage.ExecutionPlanRun, afterCommit func()) {
	if run == nil {
		return
	}
	leaseTerm, err := tr.captureExecutionLeaseTerm()
	if err != nil {
		return
	}
	tr.enqueueExecutionPlanRunRecordRetryAfterWithTerm(run, afterCommit, leaseTerm)
}

func (tr *TestRunner) enqueueExecutionPlanRunRecordRetryAfterWithTerm(run *storage.ExecutionPlanRun, afterCommit func(), leaseTerm executionLeaseTerm) {
	tr.enqueueExecutionPlanRunRecordRetryHoldingWithTerm(run, afterCommit, leaseTerm, nil)
}

// enqueueExecutionPlanRunRecordRetryHoldingWithTerm is
// enqueueExecutionPlanRunRecordRetryAfterWithTerm for a writer that hands its
// materialization hold (holdExecutionPlanRunMaterialization) to the retry: the
// retry worker owns the run's next transition, so release runs when it exits,
// or at once when no worker starts. A holding worker that exits without
// committing leaves the run's row as it was, typically still running, and a
// recovery pass of this term skipped it while it was held: it asks for a pass
// once the hold is released.
func (tr *TestRunner) enqueueExecutionPlanRunRecordRetryHoldingWithTerm(run *storage.ExecutionPlanRun, afterCommit func(), leaseTerm executionLeaseTerm, release func()) {
	holding := release != nil
	if !holding {
		release = func() {}
	}
	// A holding writer's run is left to a recovery pass when no worker
	// starts (its term ended, or another worker already writes the run), as
	// when the worker exits without committing.
	notStarted := func() {
		release()
		if holding {
			tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
		}
	}
	// A holding worker starts unless its term is known to have ended: one
	// that cannot read the lease right now retries until it can.
	termGone := !tr.executionLeaseTermCurrent(leaseTerm)
	if holding {
		termGone = tr.executionLeaseTermEnded(leaseTerm)
	}
	if run == nil || termGone {
		notStarted()
		return
	}
	snapshot := cloneExecutionPlanRunRecord(run)
	key := "run-record:" + snapshot.ID
	if !tr.beginExecutionPlanRetry(key) {
		notStarted()
		return
	}
	go func() {
		committed := false
		defer func() {
			release()
			if holding && !committed {
				tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
			}
		}()
		defer tr.endExecutionPlanRetry(key)
		// A holding worker keeps going while its term may still be current:
		// a lease read that fails does not end it, only a term known to have
		// ended (or the loss of leadership, or shutdown) does. Its write may
		// have committed already (the reply lost), and then nothing but this
		// worker hands the run's tests off: recovery lists running runs only.
		allowed := func() bool { return tr.executionPlanRetryAllowed(leaseTerm) }
		if holding {
			allowed = func() bool { return tr.executionPlanRecoveryRetryAllowed(leaseTerm) }
		}
		delay := executionPlanRetryInitialDelay
		for allowed() {
			timer := time.NewTimer(delay)
			select {
			case <-tr.shutdownDone():
				timer.Stop()
				return
			case <-timer.C:
			}
			if !allowed() {
				return
			}
			if err := tr.persistExecutionPlanRunDurableWithTerm(snapshot, leaseTerm); err == nil {
				committed = true
				if afterCommit != nil {
					afterCommit()
				}
				return
			} else {
				slog.Warn("execution-plan run record retry failed", "run_id", snapshot.ID, "status", snapshot.Status, "error", err)
				if !durableBackgroundRetryable(err) {
					return
				}
			}
			delay = min(delay*2, executionPlanRetryMaxDelay)
		}
	}()
}

func cloneExecutionPlanRunRecord(run *storage.ExecutionPlanRun) *storage.ExecutionPlanRun {
	if run == nil {
		return nil
	}
	clone := *run
	clone.Entries = append([]storage.ExecutionPlanRunEntry(nil), run.Entries...)
	clone.CompletedAt = cloneTimePtr(run.CompletedAt)
	return &clone
}

// launchNextPlanEntry advances the cursor and launches the next entry, looping
// past entries that fail to even create when the policy is skip. It returns once
// an entry is launched (waiting for completion to advance) or the run finishes.
func (tr *TestRunner) launchNextPlanEntry(runID string) error {
	leaseTerm, ok := tr.executionPlanRunLeaseTerm(runID)
	if !ok {
		return errNotExecutionLeader
	}
	return tr.launchNextPlanEntryWithTerm(runID, leaseTerm)
}

type errExecutionPlanRunRecoveryHandoff struct {
	err error
}

func (e errExecutionPlanRunRecoveryHandoff) Error() string {
	if e.err == nil {
		return "execution-plan run handed off to durable recovery"
	}
	return e.err.Error()
}

func (e errExecutionPlanRunRecoveryHandoff) Unwrap() error {
	return e.err
}

func (tr *TestRunner) launchNextPlanEntryWithTerm(runID string, leaseTerm executionLeaseTerm) error {
	for {
		tr.seqMu.Lock()
		st, ok := tr.seqPlanRuns[runID]
		if !ok {
			tr.seqMu.Unlock()
			return nil
		}
		if st.leaseTerm != leaseTerm || !tr.executionLeaseTermCurrent(leaseTerm) {
			tr.seqMu.Unlock()
			return errNotExecutionLeader
		}
		previousCursor := st.cursor
		previousTimeslotUsed := st.timeslotUsed
		st.cursor++
		// Entries a Stop plan request skipped are never launched, nor is any
		// entry once the plan was stopped (one rewound by recovery included).
		for st.cursor < len(st.entries) && st.statuses[st.cursor].Status == "skipped" {
			st.cursor++
		}
		if st.stopDetail != "" {
			for i := st.cursor; i < len(st.statuses); i++ {
				if st.statuses[i].Status == "pending" {
					st.statuses[i].Status = "skipped"
					st.statuses[i].Detail = st.stopDetail
					st.statuses[i].Stopped = true
				}
			}
			st.cursor = len(st.entries)
		}
		if st.cursor >= len(st.entries) {
			previousStatus := st.status
			st.status = "completed"
			if st.stopDetail != "" || executionPlanRunStopped(st.statuses) {
				st.status = "halted"
			}
			run := st.nextTransitionStorageRun()
			err := tr.persistExecutionPlanRunDurableWithTerm(run, st.leaseTerm)
			st.recordDurableOutcome(run, err)
			if err != nil {
				st.cursor = previousCursor
				st.status = previousStatus
				tr.seqMu.Unlock()
				if errors.Is(err, errExecutionPlanRunConflict) {
					tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
					tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
					return errExecutionPlanRunRecoveryHandoff{err: err}
				}
				return executionPlanPersistenceError("persist completed execution-plan transition", err)
			}
			st.revision = run.Revision
			delete(tr.seqPlanRuns, runID)
			tr.seqMu.Unlock()
			tr.broadcastExecutionPlanEvent("execution_plan_run_finished", run, nil)
			return nil
		}
		idx := st.cursor
		entry := st.entries[idx]
		previousEntry := st.statuses[idx]
		st.statuses[idx].Status = "running"
		st.statuses[idx].TestID = executionPlanEntryTestID(runID, idx, entry.Order)
		testID := st.statuses[idx].TestID
		materializationKey := st.statuses[idx].MaterializationKey
		planID, planName, projectID := st.planID, st.planName, st.projectID
		var timeslot *string
		if trimPtr(entry.TimeslotID) == "" && !st.timeslotUsed && trimPtr(st.timeslot) != "" {
			timeslot = st.timeslot
			st.timeslotUsed = true
		}
		subject, displayName, approval := st.attribSubject, st.attribName, st.approval
		creationActor := st.creationActor
		// Claim this entry durably before creating its queued test. This is the
		// side-effect fence for HA recovery: only the controller that advances the
		// run revision from pending to running may materialize the entry.
		claimRun := st.nextTransitionStorageRun()
		claimErr := tr.persistExecutionPlanRunDurableWithTerm(claimRun, st.leaseTerm)
		st.recordDurableOutcome(claimRun, claimErr)
		if claimErr != nil {
			st.cursor = previousCursor
			st.timeslotUsed = previousTimeslotUsed
			st.statuses[idx] = previousEntry
			tr.seqMu.Unlock()
			if errors.Is(claimErr, errExecutionPlanRunConflict) {
				tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
				tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
				return errExecutionPlanRunRecoveryHandoff{err: claimErr}
			}
			return executionPlanPersistenceError("claim execution-plan entry before materialization", claimErr)
		}
		st.revision = claimRun.Revision
		entryContext := executionPlanRunEntryContext(claimRun, claimRun.Entries[idx].PlanName, idx)
		tr.seqMu.Unlock()
		if tr.afterExecutionPlanEntryClaim != nil {
			tr.afterExecutionPlanEntryClaim()
		}

		err := tr.validateExecutionPlanApprovalMaterialization(planID, runID, approval)
		var req CreateTestRequest
		if err == nil {
			req, err = buildPlanEntryCreateRequest(planName, projectID, timeslot, entry, creationActor)
			if err == nil {
				req.MaterializationKey = materializationKey
				req.ExecutionPlanApproval = approval
				entryContext.apply(&req, entry.Order)
			}
		}
		var test *ManagedTest
		if err == nil {
			test, err = tr.createTestWithIDAndTerm(req, false, testID, leaseTerm)
		}
		if err == nil {
			err = tr.validateExecutionPlanApprovalMaterialization(planID, runID, approval)
		}
		if err != nil {
			if errors.Is(err, errNotExecutionLeader) || errors.Is(err, errStartAdmissionEvidenceStale) {
				tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
				tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
				return errExecutionPlanRunRecoveryHandoff{err: err}
			}
			if termErr := tr.requireExecutionLeaseTermCurrent(leaseTerm); termErr != nil {
				tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
				tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
				return errExecutionPlanRunRecoveryHandoff{err: errors.Join(termErr, err)}
			}
			if test != nil {
				if failErr := tr.failExecutionPlanStagedTestWithTerm(testID, err.Error(), leaseTerm, test.MaterializationKey); failErr != nil {
					tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
					tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
					return errExecutionPlanRunRecoveryHandoff{err: errors.Join(err, failErr)}
				}
			}
			halted, recordErr := tr.recordPlanEntryFailureWithTerm(runID, idx, entry, err.Error(), leaseTerm)
			if recordErr != nil {
				// claimRun already committed durably; hand off to authoritative
				// rehydration recovery rather than rewinding claimed state.
				tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
				tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
				return errExecutionPlanRunRecoveryHandoff{err: recordErr}
			}
			if halted {
				return nil
			}
			continue // skip → try the next entry
		}

		// Register the test→run mapping BEFORE starting the test. StartTest spawns
		// the run goroutine, whose backend can reach a terminal state synchronously
		// (e.g. "no generator targets configured" / archive-init failure). The
		// terminal hook advanceExecutionPlanForTest gates entirely on seqPlanByTest,
		// so registering afterward races: if the goroutine wins, the hook misses the
		// mapping and the run stalls in "running" forever. The test is QUEUED until
		// StartTest, so pre-registering is safe.
		tr.seqMu.Lock()
		st, ok = tr.seqPlanRuns[runID]
		if !ok {
			tr.seqMu.Unlock()
			if termErr := tr.requireExecutionLeaseTermCurrent(leaseTerm); termErr != nil {
				tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
				return errExecutionPlanRunRecoveryHandoff{err: termErr}
			}
			cleanupErr := tr.failExecutionPlanStagedTestWithTerm(test.ID, "execution-plan run is no longer active", leaseTerm, test.MaterializationKey)
			tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
			return errors.Join(fmt.Errorf("execution-plan run %s is no longer active", runID), cleanupErr)
		}
		if st.leaseTerm != leaseTerm || st.statuses[idx].TestID != test.ID {
			tr.seqMu.Unlock()
			tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
			tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
			return errExecutionPlanRunRecoveryHandoff{err: errNotExecutionLeader}
		}
		tr.seqMu.Unlock()
		if termErr := tr.requireExecutionLeaseTermCurrent(leaseTerm); termErr != nil {
			tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
			tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
			return errExecutionPlanRunRecoveryHandoff{err: termErr}
		}
		tr.seqMu.Lock()
		st, ok = tr.seqPlanRuns[runID]
		if !ok || st.leaseTerm != leaseTerm || st.statuses[idx].TestID != test.ID {
			tr.seqMu.Unlock()
			tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
			tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
			return errExecutionPlanRunRecoveryHandoff{err: errNotExecutionLeader}
		}
		if st.stopDetail != "" {
			// Stop plan arrived while this entry's run was being created: cancel
			// it before it starts, and end the plan run.
			stopDetail := st.stopDetail
			tr.seqMu.Unlock()
			if cleanupErr := tr.abortExecutionPlanStagedTestWithTerm(test.ID, stopDetail, leaseTerm, test.MaterializationKey); cleanupErr != nil {
				tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
				tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
				return errExecutionPlanRunRecoveryHandoff{err: cleanupErr}
			}
			if err := tr.skipStoppedPlanEntryWithTerm(runID, idx, leaseTerm); err != nil {
				tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
				tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
				return errExecutionPlanRunRecoveryHandoff{err: err}
			}
			continue
		}
		tr.seqPlanByTest[test.ID] = runID
		run := st.toStorageRun()
		tr.seqMu.Unlock()

		tr.broadcastEvent("test_created", cloneManagedTestLifecycleEvent(test))
		tr.broadcastExecutionPlanEvent("execution_plan_entry_started", run, &run.Entries[idx])
		if subject != "" {
			tr.AttributeTestCreated(test.ID, subject, displayName)
		}
		tr.AttributeTestExecutionPlanApproval(test.ID, approval)

		if err := tr.requireExecutionLeaseTermCurrent(leaseTerm); err != nil {
			if errors.Is(err, errNotExecutionLeader) {
				return errNotExecutionLeader
			}
			tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
			tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
			return errExecutionPlanRunRecoveryHandoff{err: err}
		}
		if err := tr.startExecutionPlanTestWithTerm(test.ID, leaseTerm); err != nil {
			if errors.Is(err, errNotExecutionLeader) {
				tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
				tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
				return errExecutionPlanRunRecoveryHandoff{err: err}
			}
			if errors.Is(err, errStartAdmissionEvidenceStale) && !executionPlanStartDeferred(err) {
				tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
				tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
				return errExecutionPlanRunRecoveryHandoff{err: err}
			}
			if executionPlanStartDeferred(err) {
				// Refused before admission for a passing reason (no usable
				// generator, or the fence headroom): the staged test is still
				// QUEUED and the entry still running with its TestID durable.
				// Hand the run to the sequential recovery retry, which
				// rehydrates it from that row and starts the test once
				// admission succeeds.
				tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
				tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
				return nil
			}
			// StartTest errors only before spawning the run goroutine, so no
			// terminal hook can have consumed the mapping yet. Keep the durable
			// TestID correlation, terminalize the queued row, and apply policy.
			// The mapping is this term's to drop while the run's state is
			// this term's or gone (as every other drop of an entry's mapping:
			// dropSequentialPlanTestMappingWithTerm), and to restore only
			// while the state is this term's.
			tr.dropSequentialPlanTestMappingWithTerm(runID, test.ID, leaseTerm)
			if failErr := tr.failExecutionPlanStagedTestWithTerm(test.ID, err.Error(), leaseTerm, test.MaterializationKey); failErr != nil {
				tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
				tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
				return errExecutionPlanRunRecoveryHandoff{err: errors.Join(err, failErr)}
			}
			halted, recordErr := tr.recordPlanEntryFailureWithTerm(runID, idx, entry, err.Error(), leaseTerm)
			if recordErr != nil {
				tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
				tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
				return errExecutionPlanRunRecoveryHandoff{err: recordErr}
			}
			if halted {
				return nil
			}
			continue // skip → try the next entry
		}
		return nil
	}
}

// recordPlanEntryFailure marks entry idx failed and applies its failure policy.
// Returns true if the run halted (caller should stop), false to continue (skip).
func (tr *TestRunner) recordPlanEntryFailure(runID string, idx int, entry storage.ExecutionPlanEntry, detail string) (bool, error) {
	leaseTerm, ok := tr.executionPlanRunLeaseTerm(runID)
	if !ok {
		return true, errNotExecutionLeader
	}
	return tr.recordPlanEntryFailureWithTerm(runID, idx, entry, detail, leaseTerm)
}

func (tr *TestRunner) recordPlanEntryFailureWithTerm(runID string, idx int, entry storage.ExecutionPlanEntry, detail string, leaseTerm executionLeaseTerm) (bool, error) {
	tr.seqMu.Lock()
	st, ok := tr.seqPlanRuns[runID]
	if !ok {
		tr.seqMu.Unlock()
		return true, nil
	}
	if st.leaseTerm != leaseTerm || !tr.executionLeaseTermCurrent(leaseTerm) {
		tr.seqMu.Unlock()
		return true, errNotExecutionLeader
	}
	previousStatus := st.status
	previousEntries := append([]storage.ExecutionPlanRunEntry(nil), st.statuses...)
	st.statuses[idx].Status = "failed"
	st.statuses[idx].Detail = detail
	halted := entry.FailurePolicy != "skip"
	if halted {
		st.status = "halted"
		markRemainingHalted(st, idx+1)
	}
	run := st.nextTransitionStorageRun()
	err := tr.persistExecutionPlanRunDurableWithTerm(run, st.leaseTerm)
	st.recordDurableOutcome(run, err)
	if err != nil {
		st.status = previousStatus
		st.statuses = previousEntries
		tr.seqMu.Unlock()
		if errors.Is(err, errExecutionPlanRunConflict) {
			tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
			tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
			return halted, errExecutionPlanRunRecoveryHandoff{err: err}
		}
		return halted, executionPlanPersistenceError("persist execution-plan entry failure", err)
	}
	st.revision = run.Revision
	if halted {
		delete(tr.seqPlanRuns, runID)
	}
	tr.seqMu.Unlock()
	tr.broadcastExecutionPlanEvent("execution_plan_entry_finished", run, &run.Entries[idx])
	if halted {
		tr.broadcastExecutionPlanEvent("execution_plan_run_finished", run, nil)
	}
	return halted, nil
}

// advanceExecutionPlanForTest is the terminal-state hook. For a test that is the
// active entry of a sequential plan run it records the entry's outcome and either
// halts (failure with halt policy) or launches the next entry. Non-plan tests are
// a cheap no-op.
func (tr *TestRunner) advanceExecutionPlanForTest(test *ManagedTest, terminalStatus string) error {
	if test == nil {
		return nil
	}
	tr.notifyTerminalObserver(test.ID)
	// Most tests are not owned by an execution plan. Preserve the terminal hook's
	// documented cheap no-op for those tests; failure to obtain a term matters
	// only after a durable plan mapping has actually been established.
	tr.seqMu.Lock()
	runID, mapped := tr.seqPlanByTest[test.ID]
	state := tr.seqPlanRuns[runID]
	if !mapped || state == nil {
		tr.seqMu.Unlock()
		return nil
	}
	leaseTerm := state.leaseTerm
	tr.seqMu.Unlock()
	if termErr := tr.requireExecutionLeaseTermCurrent(leaseTerm); termErr != nil {
		if errors.Is(termErr, errStartAdmissionEvidenceStale) {
			tr.enqueueExecutionPlanTestAdvanceRetryWithTerm(test.ID, terminalStatus, leaseTerm)
		}
		return termErr
	}
	return tr.advanceExecutionPlanForTestWithTerm(test, terminalStatus, leaseTerm)
}

// reconcileSequentialExecutionPlansFromStore polls active sequential execution
// plan entries whose test ran on another slot (scale-out worker) and reached a
// terminal state durably, advancing the sequential run on Primary.
func (tr *TestRunner) reconcileSequentialExecutionPlansFromStore() {
	if tr == nil || !tr.scaleOutEnabled || !tr.isPrimaryExecutionLeader() || tr.testStore == nil {
		return
	}
	type candidate struct {
		testID             string
		materializationKey string
		leaseTerm          executionLeaseTerm
	}
	tr.seqMu.Lock()
	var candidates []candidate
	for _, st := range tr.seqPlanRuns {
		if st == nil || st.status != "running" || st.cursor < 0 || st.cursor >= len(st.statuses) {
			continue
		}
		entry := st.statuses[st.cursor]
		testID := strings.TrimSpace(entry.TestID)
		if testID == "" || !strings.EqualFold(entry.Status, "running") {
			continue
		}
		if !tr.executionLeaseTermCurrent(st.leaseTerm) {
			continue
		}
		candidates = append(candidates, candidate{
			testID:             testID,
			materializationKey: strings.TrimSpace(entry.MaterializationKey),
			leaseTerm:          st.leaseTerm,
		})
	}
	tr.seqMu.Unlock()
	ownSlot := tr.runnerExecutionSlot()
	for _, item := range candidates {
		rec, err := tr.testStore.GetTest(item.testID)
		if err != nil || rec == nil {
			continue
		}
		recStatus := strings.ToUpper(strings.TrimSpace(rec.Status))
		matKey := firstNonEmpty(item.materializationKey, strings.TrimSpace(rec.MaterializationKey))
		pendingShakeoutReview := false
		pendingReviewDetail := ""
		if recStatus == "PENDING" && rec.StartedAt == nil {
			tr.mu.RLock()
			localTest := tr.tests[item.testID]
			localPendingReason := ""
			localAuthPendingReason := ""
			if localTest != nil {
				localPendingReason = localTest.PendingReason
				if localTest.StartAuthorization != nil {
					localAuthPendingReason = localTest.StartAuthorization.PendingReason
				}
			}
			tr.mu.RUnlock()
			pendingShakeoutReview, pendingReviewDetail = pendingReasonsRequireSequentialShakeoutManualReview(rec, localPendingReason, localAuthPendingReason)
		}
		if (recStatus == "SHAKEOUT_REVIEW" || pendingShakeoutReview) && rec.StartedAt == nil {
			detail := firstNonEmpty(strings.TrimSpace(rec.Error), pendingReviewDetail, "script shakeout evidence failed; full load test has not started")
			if failErr := tr.failExecutionPlanStagedTestWithTerm(rec.ID, detail, item.leaseTerm, matKey); failErr != nil && !errors.Is(failErr, errExecutionPlanTestOwnership) {
				if !errors.Is(failErr, errNotExecutionLeader) {
					slog.Warn("sequential execution-plan SHAKEOUT_REVIEW cleanup failed", "test_id", item.testID, "error", failErr)
				}
				continue
			}
			rec.Status = "FAILED"
			rec.Error = detail
		} else if tr.scaleOutEnabled && ownSlot == 0 && rec.ExecutionSlot >= 1 &&
			strings.EqualFold(strings.TrimSpace(rec.PlacementState), "in_window") &&
			(recStatus == "SHAKEOUT" || recStatus == "INITIALIZING") {
			ended, leaseErr := tr.remoteWorkerInWindowTermEnded(context.Background(), rec.ExecutionSlot, rec.ExecutionGeneration)
			if leaseErr != nil || !ended {
				continue
			}
			causeMsg := "worker controller lost slot lease during " + strings.ToLower(recStatus)
			if failErr := tr.failExecutionPlanStagedTestWithTerm(rec.ID, causeMsg, item.leaseTerm, matKey); failErr != nil && !errors.Is(failErr, errExecutionPlanTestOwnership) {
				if !errors.Is(failErr, errNotExecutionLeader) {
					slog.Warn("sequential execution-plan orphaned worker cleanup failed", "test_id", item.testID, "error", failErr)
				}
				continue
			}
			rec.Status = "FAILED"
			rec.Error = causeMsg
		} else if !isTerminalTestStatus(rec.Status) {
			continue
		}
		// Slot-0 runs advance synchronously via their own onTerminalTransition hook;
		// only advance remote worker-slot tests here (unless already stuck terminal).
		if rec.ExecutionSlot == ownSlot && rec.ExecutionSlot == 0 {
			tr.mu.RLock()
			localTest := tr.tests[item.testID]
			localActive := localTest != nil && localTest.executionCtx != nil
			tr.mu.RUnlock()
			if localActive {
				continue
			}
		}
		tr.refreshTestProjectionFromStore(item.testID)
		tr.mu.RLock()
		localTest := tr.tests[item.testID]
		errText := rec.Error
		if localTest != nil && strings.TrimSpace(localTest.Error) != "" {
			errText = localTest.Error
		}
		tr.mu.RUnlock()
		testSnap := &ManagedTest{ID: rec.ID, Status: rec.Status, Error: errText}
		if advErr := tr.advanceExecutionPlanForTestWithTerm(testSnap, rec.Status, item.leaseTerm); advErr != nil && !errors.Is(advErr, errNotExecutionLeader) {
			slog.Warn("sequential execution-plan cross-slot advancement failed", "test_id", item.testID, "error", advErr)
		}
	}
}

func (tr *TestRunner) setTerminalObserver(observer func(string)) {
	tr.terminalObserverMu.Lock()
	tr.terminalObserver = observer
	tr.terminalObserverMu.Unlock()
}

func (tr *TestRunner) notifyTerminalObserver(testID string) {
	tr.terminalObserverMu.RLock()
	observer := tr.terminalObserver
	tr.terminalObserverMu.RUnlock()
	if observer != nil && strings.TrimSpace(testID) != "" {
		observer(testID)
	}
}

func (tr *TestRunner) advanceExecutionPlanForTestWithTerm(test *ManagedTest, terminalStatus string, leaseTerm executionLeaseTerm) error {
	tr.seqMu.Lock()
	runID, ok := tr.seqPlanByTest[test.ID]
	if !ok {
		tr.seqMu.Unlock()
		return nil
	}
	st, ok := tr.seqPlanRuns[runID]
	if !ok {
		tr.seqMu.Unlock()
		return nil
	}
	if st.leaseTerm != leaseTerm {
		tr.seqMu.Unlock()
		return errNotExecutionLeader
	}
	tr.seqMu.Unlock()
	if termErr := tr.requireExecutionLeaseTermCurrent(leaseTerm); termErr != nil {
		if errors.Is(termErr, errStartAdmissionEvidenceStale) {
			tr.enqueueExecutionPlanTestAdvanceRetryWithTerm(test.ID, terminalStatus, leaseTerm)
		}
		return termErr
	}
	tr.mu.RLock()
	if live := tr.tests[test.ID]; live == test {
		test = &ManagedTest{ID: live.ID, Status: live.Status, Error: live.Error}
	}
	tr.mu.RUnlock()
	tr.seqMu.Lock()
	runID, ok = tr.seqPlanByTest[test.ID]
	if !ok {
		tr.seqMu.Unlock()
		return nil
	}
	st, ok = tr.seqPlanRuns[runID]
	if !ok {
		tr.seqMu.Unlock()
		return nil
	}
	if st.leaseTerm != leaseTerm {
		tr.seqMu.Unlock()
		return errNotExecutionLeader
	}
	idx := st.cursor
	if idx < 0 || idx >= len(st.statuses) || st.statuses[idx].TestID != test.ID {
		idx = -1
		for i := range st.statuses {
			if st.statuses[i].TestID == test.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			tr.seqMu.Unlock()
			return nil
		}
	}
	if !strings.EqualFold(st.statuses[idx].Status, "running") {
		tr.seqMu.Unlock()
		return nil
	}
	previousStatus := st.status
	previousEntries := append([]storage.ExecutionPlanRunEntry(nil), st.statuses...)
	st.statuses[idx].Status = mapTerminalEntryStatus(terminalStatus)
	switch terminalStatus {
	case "ABORTED":
		st.statuses[idx].Detail = "run aborted before completion"
	case "FAILED":
		if strings.TrimSpace(test.Error) != "" {
			st.statuses[idx].Detail = test.Error
		}
	}
	failed := terminalStatus == "FAILED" || terminalStatus == "ABORTED"
	entry := st.entries[idx]
	halted := failed && entry.FailurePolicy != "skip"
	if st.stopDetail != "" {
		// Stop plan: the run ends with its running entry, whatever the policy.
		// A run that failed on its own keeps its error.
		halted = true
		st.statuses[idx].Stopped = true
		switch {
		case terminalStatus != "FAILED":
			st.statuses[idx].Detail = st.stopDetail
		case strings.TrimSpace(test.Error) == "":
			// It failed on its own before the stop took effect.
			st.statuses[idx].Detail = "run failed before the plan stop took effect"
		}
	}
	if halted {
		st.status = "halted"
		markRemainingHalted(st, idx+1)
	}
	run := st.nextTransitionStorageRun()
	err := tr.persistExecutionPlanRunDurableWithTerm(run, st.leaseTerm)
	st.recordDurableOutcome(run, err)
	if err != nil {
		st.status = previousStatus
		st.statuses = previousEntries
		tr.seqMu.Unlock()
		if errors.Is(err, errExecutionPlanRunConflict) {
			tr.discardRehydratedSequentialPlanRun(runID, leaseTerm)
			tr.enqueueSequentialExecutionPlanRecoveryRetryWithTerm(leaseTerm)
			return errExecutionPlanRunRecoveryHandoff{err: err}
		}
		retryErr := executionPlanPersistenceError("persist execution-plan terminal entry transition", err)
		tr.enqueueExecutionPlanTestAdvanceRetryWithTerm(test.ID, terminalStatus, leaseTerm)
		return retryErr
	}
	st.revision = run.Revision
	delete(tr.seqPlanByTest, test.ID)
	if halted {
		delete(tr.seqPlanRuns, runID)
	}
	tr.seqMu.Unlock()
	tr.broadcastExecutionPlanEvent("execution_plan_entry_finished", run, &run.Entries[idx])
	if halted {
		tr.broadcastExecutionPlanEvent("execution_plan_run_finished", run, nil)
		return nil
	}
	if err := tr.launchNextPlanEntry(runID); err != nil {
		if !isExecutionPlanRecoveryHandoff(err) {
			tr.enqueueExecutionPlanRunAdvanceRetryWithTerm(runID, leaseTerm)
		}
		return err
	}
	return nil
}

const (
	executionPlanRetryInitialDelay = 25 * time.Millisecond
	executionPlanRetryMaxDelay     = time.Second
)

// executionPlanTestAdvanceRetryKey and executionPlanRunAdvanceRetryKey key the
// terminal-transition and advancement retry workers by their lease term as
// well. A worker of an ended term (still sleeping, its writes fenced) neither
// swallows the same retry for the current term nor makes recovery under the
// current term treat the run as owned by a retry.
func executionPlanTestAdvanceRetryKey(testID string, leaseTerm executionLeaseTerm) string {
	return fmt.Sprintf("test:%s:%s:%d", testID, leaseTerm.ownerID, leaseTerm.generation)
}

func executionPlanRunAdvanceRetryKey(runID string, leaseTerm executionLeaseTerm) string {
	return fmt.Sprintf("run:%s:%s:%d", runID, leaseTerm.ownerID, leaseTerm.generation)
}

// enqueueExecutionPlanTestAdvanceRetry reconciles a terminal test whose plan
// entry could not be persisted. The mapping is deliberately retained by
// advanceExecutionPlanForTest until the durable write succeeds, making retries
// idempotent. One worker per test runs while this controller remains leader and
// stops promptly once shutdown admission closes.
func (tr *TestRunner) enqueueExecutionPlanTestAdvanceRetry(testID, terminalStatus string) {
	leaseTerm, ok := tr.executionPlanTestLeaseTerm(testID)
	if !ok {
		return
	}
	tr.enqueueExecutionPlanTestAdvanceRetryWithTerm(testID, terminalStatus, leaseTerm)
}

func (tr *TestRunner) enqueueExecutionPlanTestAdvanceRetryWithTerm(testID, terminalStatus string, leaseTerm executionLeaseTerm) {
	if tr == nil || tr.executionLeaseTermEnded(leaseTerm) {
		return
	}
	key := executionPlanTestAdvanceRetryKey(testID, leaseTerm)
	if !tr.beginExecutionPlanRetry(key) {
		return
	}
	go func() {
		defer tr.endExecutionPlanRetry(key)
		delay := executionPlanRetryInitialDelay
		for tr.executionPlanRetryAllowed(leaseTerm) {
			if !tr.waitExecutionPlanRetry(delay, leaseTerm) {
				return
			}
			tr.mu.RLock()
			test := tr.tests[testID]
			var snap *ManagedTest
			if test != nil {
				snap = &ManagedTest{ID: test.ID, Error: test.Error}
			}
			tr.mu.RUnlock()
			if snap == nil {
				return
			}
			if err := tr.advanceExecutionPlanForTestWithTerm(snap, terminalStatus, leaseTerm); err == nil {
				return
			} else {
				if isExecutionPlanRecoveryHandoff(err) {
					return
				}
				slog.Warn("execution-plan terminal transition retry failed", "test_id", testID, "status", terminalStatus, "error", err)
				if !durableBackgroundRetryable(err) {
					return
				}
			}
			delay = min(delay*2, executionPlanRetryMaxDelay)
		}
	}()
}

// enqueueExecutionPlanRunAdvanceRetry resumes cursor advancement after the
// preceding entry transition committed but materializing the next entry did not.
func (tr *TestRunner) enqueueExecutionPlanRunAdvanceRetry(runID string) {
	leaseTerm, ok := tr.executionPlanRunLeaseTerm(runID)
	if !ok {
		return
	}
	tr.enqueueExecutionPlanRunAdvanceRetryWithTerm(runID, leaseTerm)
}

func isExecutionPlanRecoveryHandoff(err error) bool {
	var handoffErr errExecutionPlanRunRecoveryHandoff
	return errors.As(err, &handoffErr)
}

func (tr *TestRunner) enqueueExecutionPlanRunAdvanceRetryWithTerm(runID string, leaseTerm executionLeaseTerm) {
	if tr == nil || tr.executionLeaseTermEnded(leaseTerm) {
		return
	}
	key := executionPlanRunAdvanceRetryKey(runID, leaseTerm)
	if !tr.beginExecutionPlanRetry(key) {
		return
	}
	go func() {
		defer tr.endExecutionPlanRetry(key)
		delay := executionPlanRetryInitialDelay
		for tr.executionPlanRetryAllowed(leaseTerm) {
			if !tr.waitExecutionPlanRetry(delay, leaseTerm) {
				return
			}
			if err := tr.launchNextPlanEntryWithTerm(runID, leaseTerm); err == nil {
				return
			} else {
				if isExecutionPlanRecoveryHandoff(err) {
					return
				}
				slog.Warn("execution-plan run advancement retry failed", "run_id", runID, "error", err)
				if !durableBackgroundRetryable(err) {
					return
				}
			}
			delay = min(delay*2, executionPlanRetryMaxDelay)
		}
	}()
}

// enqueueParallelExecutionPlanPromotionRetryWithTerm retries the queue handoff
// after a parallel plan has durably committed its materialization snapshot. The
// queued tests are already recoverable at this point, so the retry is limited to
// the same immutable lease term; a successor promotes them during ordinary
// pending-test reconciliation instead of an old goroutine adopting a new term.
func (tr *TestRunner) enqueueParallelExecutionPlanPromotionRetryWithTerm(runID string, leaseTerm executionLeaseTerm) {
	if tr == nil || strings.TrimSpace(runID) == "" || tr.executionLeaseTermEnded(leaseTerm) {
		return
	}
	// Keyed by term as well: a worker still draining for an earlier term (its
	// starts are fenced out) must not swallow this term's retry.
	key := fmt.Sprintf("parallel-promotion:%s:%s:%d", runID, leaseTerm.ownerID, leaseTerm.generation)
	if !tr.beginExecutionPlanRetry(key) {
		return
	}
	go func() {
		defer tr.endExecutionPlanRetry(key)
		delay := executionPlanRetryInitialDelay
		for tr.executionPlanRetryAllowed(leaseTerm) {
			if !tr.waitExecutionPlanRetry(delay, leaseTerm) {
				return
			}
			if tr.execPlanRunStore == nil {
				return
			}
			run, loadErr := tr.execPlanRunStore.GetExecutionPlanRun(runID)
			if loadErr != nil {
				slog.Warn("parallel execution-plan queue promotion retry could not load run", "run_id", runID, "error", loadErr)
				if !durableBackgroundRetryable(loadErr) {
					return
				}
				delay = min(delay*2, executionPlanRetryMaxDelay)
				continue
			}
			previousRevision := run.Revision
			if err := tr.handoffParallelExecutionPlanTestsOnceWithTerm(run, leaseTerm); err == nil {
				if run.Revision != previousRevision {
					tr.broadcastExecutionPlanEvent("execution_plan_run_finished", run, nil)
				}
				return
			} else if executionPlanOnlyDeferredStarts(err) {
				slog.Info("parallel execution-plan entries wait to be admitted", "run_id", runID, "error", err)
				delay = min(delay*2, executionPlanDeferredRetryMaxDelay)
				continue
			} else {
				slog.Warn("parallel execution-plan queue promotion retry failed", "run_id", runID, "error", err)
				if !durableBackgroundRetryable(err) {
					return
				}
			}
			delay = min(delay*2, executionPlanRetryMaxDelay)
		}
	}()
}

func (tr *TestRunner) beginExecutionPlanRetry(key string) bool {
	tr.seqMu.Lock()
	defer tr.seqMu.Unlock()
	if tr.seqPlanRetrying == nil {
		tr.seqPlanRetrying = make(map[string]struct{})
	}
	if _, exists := tr.seqPlanRetrying[key]; exists {
		return false
	}
	tr.seqPlanRetrying[key] = struct{}{}
	return true
}

func (tr *TestRunner) endExecutionPlanRetry(key string) {
	tr.seqMu.Lock()
	delete(tr.seqPlanRetrying, key)
	tr.seqMu.Unlock()
}

func (tr *TestRunner) executionPlanRetryAllowed(leaseTerms ...executionLeaseTerm) bool {
	if tr == nil || !tr.isPrimaryExecutionLeader() {
		return false
	}
	if len(leaseTerms) > 0 && tr.executionLeaseTermEnded(leaseTerms[0]) {
		return false
	}
	tr.mu.RLock()
	shuttingDown := tr.shuttingDown
	tr.mu.RUnlock()
	return !shuttingDown
}

func (tr *TestRunner) waitExecutionPlanRetry(delay time.Duration, leaseTerms ...executionLeaseTerm) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-tr.shutdownDone():
		return false
	}
	return tr.executionPlanRetryAllowed(leaseTerms...)
}

func (tr *TestRunner) executionPlanRunLeaseTerm(runID string) (executionLeaseTerm, bool) {
	tr.seqMu.Lock()
	defer tr.seqMu.Unlock()
	state := tr.seqPlanRuns[runID]
	if state == nil || !tr.executionLeaseTermCurrent(state.leaseTerm) {
		return executionLeaseTerm{}, false
	}
	return state.leaseTerm, true
}

func (tr *TestRunner) executionPlanTestLeaseTerm(testID string) (executionLeaseTerm, bool) {
	tr.seqMu.Lock()
	defer tr.seqMu.Unlock()
	runID := tr.seqPlanByTest[testID]
	state := tr.seqPlanRuns[runID]
	if state == nil || !tr.executionLeaseTermCurrent(state.leaseTerm) {
		return executionLeaseTerm{}, false
	}
	return state.leaseTerm, true
}

// markRemainingSkipped marks entries from index `from` onward as skipped (caller
// holds seqMu).
func markRemainingSkipped(st *seqPlanRunState, from int) {
	for i := from; i < len(st.statuses); i++ {
		if st.statuses[i].Status == "pending" {
			st.statuses[i].Status = "skipped"
			st.statuses[i].Detail = "skipped after a prior failure halted the plan"
		}
	}
}

// markRemainingHalted skips the entries a halted run will not start: those
// Stop plan kept from starting carry the stop, others the failure that halted
// the plan.
func markRemainingHalted(st *seqPlanRunState, from int) {
	if st.stopDetail == "" {
		markRemainingSkipped(st, from)
		return
	}
	for i := from; i < len(st.statuses); i++ {
		if st.statuses[i].Status == "pending" {
			st.statuses[i].Status = "skipped"
			st.statuses[i].Detail = st.stopDetail
			st.statuses[i].Stopped = true
		}
	}
}

func mapTerminalEntryStatus(terminalStatus string) string {
	switch terminalStatus {
	case "FAILED", "ABORTED":
		return "failed"
	default:
		return "complete"
	}
}

func (tr *TestRunner) persistExecutionPlanRun(run *storage.ExecutionPlanRun) {
	if err := tr.persistExecutionPlanRunDurable(run); err != nil {
		slog.Error("failed to persist execution-plan run transition", "plan_id", run.PlanID, "run_id", run.ID, "status", run.Status, "error", err)
	}
}

// createExecutionPlanRunDurable is the only valid way to cross a plan
// materialization's durable side-effect boundary. Production stores implement
// the atomic extension; the Save fallback keeps focused in-memory test doubles
// working but is never used by SQLite/PostgreSQL.
func (tr *TestRunner) createExecutionPlanRunDurable(run *storage.ExecutionPlanRun) (bool, error) {
	leaseTerm, err := tr.captureExecutionLeaseTerm()
	if err != nil {
		return false, err
	}
	return tr.createExecutionPlanRunDurableWithTerm(run, leaseTerm)
}

func (tr *TestRunner) createExecutionPlanRunDurableWithTerm(run *storage.ExecutionPlanRun, leaseTerm executionLeaseTerm) (bool, error) {
	if tr == nil || tr.execPlanRunStore == nil || run == nil {
		return true, nil
	}
	if !tr.executionLeaseTermCurrent(leaseTerm) {
		return false, errNotExecutionLeader
	}
	if run.Revision < 1 {
		run.Revision = 1
	}
	if store, ok := tr.execPlanRunStore.(atomicExecutionPlanRunPersistence); ok {
		if run.TransitionToken == "" {
			run.TransitionToken = uuid.NewString()
		}
		created := false
		err := retryDurableTransition(func() error {
			if !tr.executionLeaseTermCurrent(leaseTerm) {
				return errNotExecutionLeader
			}
			var err error
			if tr.durableExecutionFence {
				fencedStore, fenced := tr.execPlanRunStore.(leaseTermFencedExecutionPlanRunPersistence)
				if !fenced {
					return fmt.Errorf("execution-plan run storage does not support lease-term fencing")
				}
				created, err = fencedStore.CreateExecutionPlanRunIfAbsentAndLeaseTermHeld(run, executionLeaseName, leaseTerm.ownerID, leaseTerm.generation)
			} else {
				created, err = store.CreateExecutionPlanRunIfAbsent(run)
			}
			if err == nil && !created && !tr.executionLeaseTermCurrent(leaseTerm) {
				return errNotExecutionLeader
			}
			if err == nil && !created {
				current, loadErr := tr.execPlanRunStore.GetExecutionPlanRun(run.ID)
				if loadErr != nil {
					return loadErr
				}
				if current != nil && current.TransitionToken == run.TransitionToken {
					created = true
					run.Revision = current.Revision
					return nil
				}
			}
			return err
		})
		if err != nil {
			current, loadErr := tr.execPlanRunStore.GetExecutionPlanRun(run.ID)
			if loadErr == nil && current != nil && current.TransitionToken == run.TransitionToken {
				run.Revision = current.Revision
				return true, nil
			}
		}
		return created, err
	}
	if tr.durableExecutionFence {
		return false, fmt.Errorf("execution-plan run storage does not support atomic lease-term fencing")
	}
	if err := retryDurableTransition(func() error {
		if !tr.executionLeaseTermCurrent(leaseTerm) {
			return errNotExecutionLeader
		}
		return tr.execPlanRunStore.SaveExecutionPlanRun(run)
	}); err != nil {
		return false, err
	}
	return true, nil
}

func (tr *TestRunner) persistExecutionPlanRunDurable(run *storage.ExecutionPlanRun) error {
	leaseTerm, err := tr.captureExecutionLeaseTerm()
	if err != nil {
		return err
	}
	return tr.persistExecutionPlanRunDurableWithTerm(run, leaseTerm)
}

func (tr *TestRunner) persistExecutionPlanRunDurableWithTerm(run *storage.ExecutionPlanRun, leaseTerm executionLeaseTerm) error {
	if tr == nil || tr.execPlanRunStore == nil || run == nil {
		return nil
	}
	if termErr := tr.requireExecutionLeaseTermCurrent(leaseTerm); termErr != nil {
		if errors.Is(termErr, errNotExecutionLeader) {
			return termErr
		}
		return errors.Join(errNotExecutionLeader, termErr)
	}
	if store, ok := tr.execPlanRunStore.(atomicExecutionPlanRunPersistence); ok && run.Revision > 0 {
		if run.TransitionToken == "" {
			run.TransitionToken = uuid.New().String()
		}
		expectedRevision := run.Revision
		// A transport error does not establish whether the database committed:
		// the write can still be in flight even if an immediate read observes the
		// old revision. Submit once, then reconcile; background workers retry the
		// idempotent CAS only after this call reports an unknown outcome.
		run.Revision = expectedRevision
		var updated bool
		var err error
		if tr.durableExecutionFence {
			fencedStore, ok := tr.execPlanRunStore.(leaseTermFencedExecutionPlanRunPersistence)
			if !ok {
				return fmt.Errorf("execution-plan run storage does not support lease-term fencing")
			}
			updated, err = fencedStore.CompareAndSwapExecutionPlanRunIfLeaseTermHeld(run, expectedRevision, executionLeaseName, leaseTerm.ownerID, leaseTerm.generation)
		} else {
			updated, err = store.CompareAndSwapExecutionPlanRun(run, expectedRevision)
		}
		if err == nil && updated {
			return nil
		}
		if err == nil && !updated {
			if termErr := tr.requireExecutionLeaseTermCurrent(leaseTerm); termErr != nil {
				if errors.Is(termErr, errNotExecutionLeader) {
					return termErr
				}
				return errors.Join(errNotExecutionLeader, termErr)
			}
			// A retry can miss because its earlier, ambiguously acknowledged CAS
			// committed after the first reconciliation read. The per-transition token
			// distinguishes that case from another controller's otherwise identical
			// transition.
			current, reloadErr := tr.reloadExecutionPlanRunForTransition(run.ID)
			if reloadErr == nil && executionPlanRunTransitionMatches(current, run, expectedRevision) {
				run.Revision = current.Revision
				run.UpdatedAt = current.UpdatedAt
				run.CompletedAt = cloneTimePtr(current.CompletedAt)
				return nil
			}
			if reloadErr != nil {
				return fmt.Errorf("%w: reload run %s after CAS miss at revision %d: %v", errExecutionPlanRunCommitUnknown, run.ID, expectedRevision, reloadErr)
			}
			return fmt.Errorf("%w: run %s expected revision %d, durable revision is %d", errExecutionPlanRunConflict, run.ID, expectedRevision, current.Revision)
		}

		current, reloadErr := tr.reloadExecutionPlanRunForTransition(run.ID)
		if reloadErr == nil && executionPlanRunTransitionMatches(current, run, expectedRevision) {
			run.Revision = current.Revision
			run.UpdatedAt = current.UpdatedAt
			run.CompletedAt = cloneTimePtr(current.CompletedAt)
			return nil
		}
		run.Revision = expectedRevision
		if err != nil {
			if reloadErr != nil {
				return fmt.Errorf("%w: reconcile run %s after CAS error %v: %v", errExecutionPlanRunCommitUnknown, run.ID, err, reloadErr)
			}
			return fmt.Errorf("%w: run %s CAS failed: %v", errExecutionPlanRunCommitUnknown, run.ID, err)
		}
		if reloadErr != nil {
			return errors.Join(fmt.Errorf("%w: run %s expected revision %d", errExecutionPlanRunConflict, run.ID, expectedRevision), reloadErr)
		}
		return fmt.Errorf("%w: run %s expected revision %d, durable revision is %d", errExecutionPlanRunConflict, run.ID, expectedRevision, current.Revision)
	}
	if tr.durableExecutionFence {
		return fmt.Errorf("execution-plan run storage does not support atomic lease-term fencing")
	}
	return retryDurableTransition(func() error {
		if !tr.executionLeaseTermCurrent(leaseTerm) {
			return errNotExecutionLeader
		}
		return tr.execPlanRunStore.SaveExecutionPlanRun(run)
	})
}

func (tr *TestRunner) reloadExecutionPlanRunForTransition(runID string) (*storage.ExecutionPlanRun, error) {
	var current *storage.ExecutionPlanRun
	err := retryDurableTransition(func() error {
		var err error
		current, err = tr.execPlanRunStore.GetExecutionPlanRun(runID)
		if err != nil {
			return err
		}
		if current == nil {
			return fmt.Errorf("execution-plan run %s was not found", runID)
		}
		return nil
	})
	return current, err
}

func executionPlanRunTransitionMatches(current, intended *storage.ExecutionPlanRun, expectedRevision int64) bool {
	if current == nil || intended == nil || current.ID != intended.ID || current.Revision != expectedRevision+1 ||
		current.Status != intended.Status || current.PlanID != intended.PlanID ||
		normalizeProjectID(current.ProjectID) != normalizeProjectID(intended.ProjectID) || current.RunMode != intended.RunMode ||
		current.TransitionToken != intended.TransitionToken ||
		!sameOptionalTime(current.CompletedAt, intended.CompletedAt) {
		return false
	}
	currentEntries, currentErr := json.Marshal(current.Entries)
	intendedEntries, intendedErr := json.Marshal(intended.Entries)
	return currentErr == nil && intendedErr == nil && string(currentEntries) == string(intendedEntries)
}

func sameOptionalTime(left, right *time.Time) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.Equal(*right)
}

func (tr *TestRunner) loadExistingExecutionPlanRun(runID, planID, projectID, runMode string) (*storage.ExecutionPlanRun, error) {
	if tr == nil || tr.execPlanRunStore == nil {
		return nil, executionPlanPersistenceError("reload conflicting execution-plan run", fmt.Errorf("execution-plan run storage is not configured"))
	}
	existing, err := tr.execPlanRunStore.GetExecutionPlanRun(runID)
	if err != nil {
		return nil, executionPlanPersistenceError("reload conflicting execution-plan run", err)
	}
	if existing == nil {
		return nil, executionPlanPersistenceError("reload conflicting execution-plan run", fmt.Errorf("run %s was not found after an atomic create conflict", runID))
	}
	if existing.PlanID != planID || normalizeProjectID(existing.ProjectID) != normalizeProjectID(projectID) || existing.RunMode != runMode {
		return nil, fmt.Errorf("execution-plan run id %q is already used by another materialization", runID)
	}
	return existing, nil
}

func (tr *TestRunner) broadcastExecutionPlanEvent(eventType string, run *storage.ExecutionPlanRun, entry *storage.ExecutionPlanRunEntry) {
	if tr == nil || tr.hub == nil || run == nil {
		return
	}
	msg := map[string]any{
		"type":       eventType,
		"plan_id":    run.PlanID,
		"run_id":     run.ID,
		"project_id": normalizeProjectID(run.ProjectID),
		"run_status": run.Status,
		"timestamp":  time.Now(),
	}
	if entry != nil {
		msg["entry_order"] = entry.Order
		msg["entry_status"] = entry.Status
		msg["scenario_id"] = entry.ScenarioID
		if entry.TestID != "" {
			msg["test_id"] = entry.TestID
		}
	}
	tr.hub.BroadcastJSON(msg)
}

// skipStoppedPlanEntryWithTerm records an entry Stop plan cancelled before its
// run started.
func (tr *TestRunner) skipStoppedPlanEntryWithTerm(runID string, idx int, leaseTerm executionLeaseTerm) error {
	tr.seqMu.Lock()
	defer tr.seqMu.Unlock()
	st := tr.seqPlanRuns[runID]
	if st == nil || idx < 0 || idx >= len(st.statuses) {
		return nil
	}
	if st.leaseTerm != leaseTerm || !tr.executionLeaseTermCurrent(leaseTerm) {
		return errNotExecutionLeader
	}
	previous := st.statuses[idx]
	st.statuses[idx].Status = "skipped"
	st.statuses[idx].Detail = st.stopDetail
	st.statuses[idx].Stopped = true
	run := st.nextTransitionStorageRun()
	err := tr.persistExecutionPlanRunDurableWithTerm(run, st.leaseTerm)
	st.recordDurableOutcome(run, err)
	if err != nil {
		st.statuses[idx] = previous
		return executionPlanPersistenceError("persist an entry stopped before it started", err)
	}
	st.revision = run.Revision
	return nil
}
