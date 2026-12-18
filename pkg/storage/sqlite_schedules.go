package storage

// SQLite store — schedules. Split from sqlite.go (same package, behavior-preserving).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

func (s *SQLiteStore) SaveScenarioSchedule(schedule *ScenarioSchedule) error {
	if schedule == nil {
		return errors.New("schedule is required")
	}
	if strings.TrimSpace(schedule.ID) == "" {
		return errors.New("schedule id is required")
	}
	if strings.TrimSpace(schedule.ScenarioID) == "" {
		return errors.New("schedule scenario_id is required")
	}
	if err := rejectAllProjectsProjectID(schedule.ProjectID); err != nil {
		return err
	}
	if strings.TrimSpace(schedule.Name) == "" {
		return errors.New("schedule name is required")
	}
	if strings.TrimSpace(schedule.CronExpr) == "" {
		return errors.New("schedule cron_expr is required")
	}
	if schedule.CreatedAt.IsZero() {
		schedule.CreatedAt = time.Now()
	}
	if schedule.UpdatedAt.IsZero() {
		schedule.UpdatedAt = time.Now()
	}
	schedule.ProjectID = normalizeProjectID(schedule.ProjectID)
	originalRevision := schedule.Revision
	if schedule.Revision < 1 {
		schedule.Revision = 1
	}
	committed := false
	defer func() {
		if !committed {
			schedule.Revision = originalRevision
		}
	}()
	governanceJSON, err := json.Marshal(schedule.Governance)
	if err != nil {
		return fmt.Errorf("marshal scenario schedule governance: %w", err)
	}
	blackoutWindowsJSON, err := json.Marshal(schedule.BlackoutWindows)
	if err != nil {
		return fmt.Errorf("marshal scenario schedule blackout windows: %w", err)
	}
	maintenanceWindowsJSON, err := json.Marshal(schedule.MaintenanceWindows)
	if err != nil {
		return fmt.Errorf("marshal scenario schedule maintenance windows: %w", err)
	}
	availabilityWindowsJSON, err := json.Marshal(schedule.AvailabilityWindows)
	if err != nil {
		return fmt.Errorf("marshal scenario schedule availability windows: %w", err)
	}
	analysisPolicySelectionsJSON, err := json.Marshal(schedule.AnalysisPolicySelections)
	if err != nil {
		return fmt.Errorf("marshal scenario schedule analysis policy selections: %w", err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := bindScenarioScheduleParent(tx, schedule); err != nil {
		return err
	}
	result, err := tx.Exec(`INSERT INTO scenario_schedules (id, scenario_id, project_id, revision, name, cron_expr, timezone, release_id, timeslot_id, run_name_template, enabled, approval_policy, missed_run_policy, conflict_summary, next_required_action, pending_approval_id, owner_subject, owner_display_name, governance_json, blackout_windows_json, maintenance_windows_json, availability_windows_json, analysis_policy_selections_json, last_run_test_id, last_run_at, next_run_at, disabled_from, disabled_until, last_error, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET revision=excluded.revision, name=excluded.name, cron_expr=excluded.cron_expr,
		timezone=excluded.timezone, release_id=excluded.release_id, timeslot_id=excluded.timeslot_id, run_name_template=excluded.run_name_template,
		enabled=excluded.enabled, approval_policy=excluded.approval_policy, missed_run_policy=excluded.missed_run_policy,
		conflict_summary=excluded.conflict_summary, next_required_action=excluded.next_required_action, pending_approval_id=excluded.pending_approval_id,
		owner_subject=excluded.owner_subject, owner_display_name=excluded.owner_display_name,
		governance_json=excluded.governance_json, blackout_windows_json=excluded.blackout_windows_json,
		maintenance_windows_json=excluded.maintenance_windows_json, availability_windows_json=excluded.availability_windows_json,
		analysis_policy_selections_json=excluded.analysis_policy_selections_json, last_run_test_id=excluded.last_run_test_id, last_run_at=excluded.last_run_at,
		next_run_at=excluded.next_run_at, disabled_from=excluded.disabled_from, disabled_until=excluded.disabled_until, last_error=excluded.last_error, updated_at=excluded.updated_at
		WHERE scenario_schedules.scenario_id=excluded.scenario_id AND scenario_schedules.project_id=excluded.project_id`,
		schedule.ID, schedule.ScenarioID, schedule.ProjectID, schedule.Revision, schedule.Name, schedule.CronExpr, schedule.Timezone, nullableString(schedule.ReleaseID), nullableString(schedule.TimeslotID), schedule.RunNameTemplate, schedule.Enabled, schedule.ApprovalPolicy, schedule.MissedRunPolicy, schedule.ConflictSummary, schedule.NextRequiredAction, nullableString(schedule.PendingApprovalID), schedule.OwnerSubject, schedule.OwnerDisplayName, string(governanceJSON), string(blackoutWindowsJSON), string(maintenanceWindowsJSON), string(availabilityWindowsJSON), string(analysisPolicySelectionsJSON),
		nullableString(schedule.LastRunTestID), schedule.LastRunAt, schedule.NextRunAt, schedule.DisabledFrom, schedule.DisabledUntil, schedule.LastError, schedule.CreatedAt, schedule.UpdatedAt)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return fmt.Errorf("scenario schedule %q belongs to another scenario or project", schedule.ID)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

// SaveScenarioScheduleWithApproval commits the schedule revision and its
// pending approval as one durable unit. This prevents a crash or partial write
// from leaving pending_approval_id dangling.
func (s *SQLiteStore) SaveScenarioScheduleWithApproval(schedule *ScenarioSchedule, approval *ScenarioScheduleApproval, expectedRevision int) (bool, error) {
	var originalScheduleRev, originalApprovalRev int
	if schedule != nil {
		originalScheduleRev = schedule.Revision
	}
	if approval != nil {
		originalApprovalRev = approval.ScheduleRevision
	}
	committed := false
	defer func() {
		if !committed {
			if schedule != nil {
				schedule.Revision = originalScheduleRev
			}
			if approval != nil {
				approval.ScheduleRevision = originalApprovalRev
			}
		}
	}()
	governanceJSON, blackoutJSON, maintenanceJSON, availabilityJSON, analysisPolicySelectionsJSON, err := prepareScenarioSchedule(schedule)
	if err != nil {
		return false, err
	}
	if err := prepareScenarioScheduleApproval(approval); err != nil {
		return false, err
	}
	if approval.ScheduleID != schedule.ID || schedule.PendingApprovalID != approval.ID {
		return false, errors.New("schedule and approval identifiers do not match")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if err := bindScenarioScheduleParent(tx, schedule); err != nil {
		return false, err
	}
	if strings.TrimSpace(approval.ScenarioID) != "" && approval.ScenarioID != schedule.ScenarioID {
		return false, errors.New("schedule and approval scenario identifiers do not match")
	}
	approval.ScenarioID = schedule.ScenarioID
	approval.ProjectID = schedule.ProjectID
	// The approval row names the schedule (approvals.schedule_id is a key),
	// so the schedule goes first. Its pending_approval_id has no key, but it
	// is still set only once the approval is in place, in this transaction,
	// so no committed or visible row names a missing approval.
	var result sql.Result
	if expectedRevision == 0 {
		result, err = tx.Exec(`INSERT INTO scenario_schedules (id, scenario_id, project_id, revision, name, cron_expr, timezone, release_id, timeslot_id, run_name_template, enabled, approval_policy, missed_run_policy, conflict_summary, next_required_action, pending_approval_id, owner_subject, owner_display_name, governance_json, blackout_windows_json, maintenance_windows_json, availability_windows_json, analysis_policy_selections_json, last_run_test_id, last_run_at, next_run_at, disabled_from, disabled_until, last_error, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO NOTHING`,
			schedule.ID, schedule.ScenarioID, schedule.ProjectID, schedule.Revision, schedule.Name, schedule.CronExpr, schedule.Timezone, nullableString(schedule.ReleaseID), nullableString(schedule.TimeslotID), schedule.RunNameTemplate, schedule.Enabled, schedule.ApprovalPolicy, schedule.MissedRunPolicy, schedule.ConflictSummary, schedule.NextRequiredAction, nil, schedule.OwnerSubject, schedule.OwnerDisplayName, governanceJSON, blackoutJSON, maintenanceJSON, availabilityJSON, analysisPolicySelectionsJSON,
			nullableString(schedule.LastRunTestID), schedule.LastRunAt, schedule.NextRunAt, schedule.DisabledFrom, schedule.DisabledUntil, schedule.LastError, schedule.CreatedAt, schedule.UpdatedAt)
	} else {
		schedule.Revision = expectedRevision + 1
		approval.ScheduleRevision = schedule.Revision
		result, err = tx.Exec(`UPDATE scenario_schedules SET revision=?, name=?, cron_expr=?, timezone=?, release_id=?, timeslot_id=?, run_name_template=?, enabled=?, approval_policy=?, missed_run_policy=?, conflict_summary=?, next_required_action=?, pending_approval_id=?, owner_subject=?, owner_display_name=?, governance_json=?, blackout_windows_json=?, maintenance_windows_json=?, availability_windows_json=?, analysis_policy_selections_json=?, last_run_test_id=?, last_run_at=?, next_run_at=?, disabled_from=?, disabled_until=?, last_error=?, updated_at=? WHERE id=? AND scenario_id=? AND project_id=? AND COALESCE(revision, 1)=?`,
			schedule.Revision, schedule.Name, schedule.CronExpr, schedule.Timezone, nullableString(schedule.ReleaseID), nullableString(schedule.TimeslotID), schedule.RunNameTemplate, schedule.Enabled, schedule.ApprovalPolicy, schedule.MissedRunPolicy, schedule.ConflictSummary, schedule.NextRequiredAction, nil, schedule.OwnerSubject, schedule.OwnerDisplayName, governanceJSON, blackoutJSON, maintenanceJSON, availabilityJSON, analysisPolicySelectionsJSON, nullableString(schedule.LastRunTestID), schedule.LastRunAt, schedule.NextRunAt, schedule.DisabledFrom, schedule.DisabledUntil, schedule.LastError, schedule.UpdatedAt, schedule.ID, schedule.ScenarioID, schedule.ProjectID, expectedRevision)
	}
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return false, err
	}
	// A schedule can reference only one actionable approval. Close any older
	// pending request in the same transaction so history remains truthful and an
	// obsolete approval cannot remain permanently unresolvable.
	if _, err = tx.Exec(`UPDATE scenario_schedule_approvals
		SET status='superseded', resolved_at=?, decision_reason=?, updated_at=?
		WHERE schedule_id=? AND status='pending' AND id<>?`,
		approval.UpdatedAt, "superseded by a newer schedule revision", approval.UpdatedAt, schedule.ID, approval.ID); err != nil {
		return false, err
	}
	approvalResult, err := tx.Exec(`INSERT INTO scenario_schedule_approvals (id, schedule_id, scenario_id, project_id, schedule_revision, policy, status, requested_by, requested_at, resolved_by, resolved_at, decision_reason, required_role, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET schedule_revision=excluded.schedule_revision, policy=excluded.policy, status=excluded.status,
		requested_by=excluded.requested_by, requested_at=excluded.requested_at, resolved_by=excluded.resolved_by,
		resolved_at=excluded.resolved_at, decision_reason=excluded.decision_reason, required_role=excluded.required_role,
		updated_at=excluded.updated_at
		WHERE scenario_schedule_approvals.schedule_id=excluded.schedule_id
			AND scenario_schedule_approvals.scenario_id=excluded.scenario_id
			AND scenario_schedule_approvals.project_id=excluded.project_id`,
		approval.ID, approval.ScheduleID, approval.ScenarioID, approval.ProjectID, approval.ScheduleRevision, approval.Policy, approval.Status, approval.RequestedBy, approval.RequestedAt, approval.ResolvedBy, approval.ResolvedAt, approval.DecisionReason, approval.RequiredRole, approval.CreatedAt, approval.UpdatedAt)
	if err != nil {
		return false, err
	}
	approvalAffected, err := approvalResult.RowsAffected()
	if err != nil {
		return false, err
	}
	if approvalAffected != 1 {
		return false, errors.New("schedule approval belongs to another schedule")
	}
	if _, err := tx.Exec(`UPDATE scenario_schedules SET pending_approval_id=? WHERE id=?`, approval.ID, schedule.ID); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	committed = true
	return true, nil
}

// CreateScenarioScheduleIfAbsent creates a schedule without replacing an
// existing row. This is the create half of the schedule CAS contract.
func (s *SQLiteStore) CreateScenarioScheduleIfAbsent(schedule *ScenarioSchedule) (bool, error) {
	var originalRevision int
	if schedule != nil {
		originalRevision = schedule.Revision
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	created, err := createScenarioScheduleIfAbsentWithExecutor(tx, schedule)
	if err != nil || !created {
		if schedule != nil {
			schedule.Revision = originalRevision
		}
		return created, err
	}
	if err := tx.Commit(); err != nil {
		if schedule != nil {
			schedule.Revision = originalRevision
		}
		return false, err
	}
	return true, nil
}

func createScenarioScheduleIfAbsentWithExecutor(executor testSaveExecutor, schedule *ScenarioSchedule) (bool, error) {
	var originalRevision int
	if schedule != nil {
		originalRevision = schedule.Revision
	}
	governanceJSON, blackoutJSON, maintenanceJSON, availabilityJSON, analysisPolicySelectionsJSON, err := prepareScenarioSchedule(schedule)
	if err != nil {
		if schedule != nil {
			schedule.Revision = originalRevision
		}
		return false, err
	}
	if err := bindScenarioScheduleParent(executor, schedule); err != nil {
		schedule.Revision = originalRevision
		return false, err
	}
	result, err := executor.Exec(`INSERT INTO scenario_schedules (id, scenario_id, project_id, revision, name, cron_expr, timezone, release_id, timeslot_id, run_name_template, enabled, approval_policy, missed_run_policy, conflict_summary, next_required_action, pending_approval_id, owner_subject, owner_display_name, governance_json, blackout_windows_json, maintenance_windows_json, availability_windows_json, analysis_policy_selections_json, last_run_test_id, last_run_at, next_run_at, disabled_from, disabled_until, last_error, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO NOTHING`,
		schedule.ID, schedule.ScenarioID, schedule.ProjectID, schedule.Revision, schedule.Name, schedule.CronExpr, schedule.Timezone, nullableString(schedule.ReleaseID), nullableString(schedule.TimeslotID), schedule.RunNameTemplate, schedule.Enabled, schedule.ApprovalPolicy, schedule.MissedRunPolicy, schedule.ConflictSummary, schedule.NextRequiredAction, nullableString(schedule.PendingApprovalID), schedule.OwnerSubject, schedule.OwnerDisplayName, governanceJSON, blackoutJSON, maintenanceJSON, availabilityJSON, analysisPolicySelectionsJSON,
		nullableString(schedule.LastRunTestID), schedule.LastRunAt, schedule.NextRunAt, schedule.DisabledFrom, schedule.DisabledUntil, schedule.LastError, schedule.CreatedAt, schedule.UpdatedAt)
	if err != nil {
		schedule.Revision = originalRevision
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		schedule.Revision = originalRevision
		return false, err
	}
	return true, nil
}

// UpdateScenarioScheduleIfRevision updates only an existing row whose revision
// still matches the caller's snapshot. It cannot resurrect a deleted schedule.
func (s *SQLiteStore) UpdateScenarioScheduleIfRevision(schedule *ScenarioSchedule, expectedRevision int) (bool, error) {
	originalRevision := 0
	if schedule != nil {
		originalRevision = schedule.Revision
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	updated, err := updateScenarioScheduleIfRevisionWithExecutor(tx, schedule, expectedRevision)
	if err != nil || !updated {
		if schedule != nil {
			schedule.Revision = originalRevision
		}
		return updated, err
	}
	if err := tx.Commit(); err != nil {
		if schedule != nil {
			schedule.Revision = originalRevision
		}
		return false, err
	}
	return true, nil
}

func updateScenarioScheduleIfRevisionWithExecutor(executor testSaveExecutor, schedule *ScenarioSchedule, expectedRevision int) (bool, error) {
	var originalRevision int
	if schedule != nil {
		originalRevision = schedule.Revision
	}
	governanceJSON, blackoutJSON, maintenanceJSON, availabilityJSON, analysisPolicySelectionsJSON, err := prepareScenarioSchedule(schedule)
	if err != nil {
		if schedule != nil {
			schedule.Revision = originalRevision
		}
		return false, err
	}
	if expectedRevision < 1 {
		schedule.Revision = originalRevision
		return false, errors.New("expected scenario schedule revision must be positive")
	}
	if err := bindScenarioScheduleParent(executor, schedule); err != nil {
		schedule.Revision = originalRevision
		return false, err
	}
	nextRevision := expectedRevision + 1
	result, err := executor.Exec(`UPDATE scenario_schedules SET revision=?, name=?, cron_expr=?, timezone=?, release_id=?, timeslot_id=?, run_name_template=?, enabled=?, approval_policy=?, missed_run_policy=?, conflict_summary=?, next_required_action=?, pending_approval_id=?, owner_subject=?, owner_display_name=?, governance_json=?, blackout_windows_json=?, maintenance_windows_json=?, availability_windows_json=?, analysis_policy_selections_json=?, last_run_test_id=?, last_run_at=?, next_run_at=?, disabled_from=?, disabled_until=?, last_error=?, updated_at=? WHERE id=? AND scenario_id=? AND project_id=? AND COALESCE(revision, 1)=?`,
		nextRevision, schedule.Name, schedule.CronExpr, schedule.Timezone, nullableString(schedule.ReleaseID), nullableString(schedule.TimeslotID), schedule.RunNameTemplate, schedule.Enabled, schedule.ApprovalPolicy, schedule.MissedRunPolicy, schedule.ConflictSummary, schedule.NextRequiredAction, nullableString(schedule.PendingApprovalID), schedule.OwnerSubject, schedule.OwnerDisplayName, governanceJSON, blackoutJSON, maintenanceJSON, availabilityJSON, analysisPolicySelectionsJSON,
		nullableString(schedule.LastRunTestID), schedule.LastRunAt, schedule.NextRunAt, schedule.DisabledFrom, schedule.DisabledUntil, schedule.LastError, schedule.UpdatedAt,
		schedule.ID, schedule.ScenarioID, schedule.ProjectID, expectedRevision)
	if err != nil {
		schedule.Revision = originalRevision
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		schedule.Revision = originalRevision
		return false, err
	}
	if affected != 1 {
		schedule.Revision = originalRevision
		return false, nil
	}
	schedule.Revision = nextRevision
	return true, nil
}

// CreateScenarioScheduleIfAbsentAndLeaseHeld and
// UpdateScenarioScheduleIfRevisionAndLeaseHeld combine the execution-epoch
// fence with the schedule CAS in one transaction. A sweep that loses execution
// leadership while blocked in storage therefore cannot create or advance
// schedule state after a successor takes over.
func (s *SQLiteStore) CreateScenarioScheduleIfAbsentAndLeaseHeld(schedule *ScenarioSchedule, leaseName, leaseOwnerID string) (bool, error) {
	var originalRevision int
	if schedule != nil {
		originalRevision = schedule.Revision
	}
	changed, err := s.withLeaseOwnerTx(leaseName, leaseOwnerID, func(tx *storeTx) (bool, error) {
		return createScenarioScheduleIfAbsentWithExecutor(tx, schedule)
	})
	if (err != nil || !changed) && schedule != nil {
		schedule.Revision = originalRevision
	}
	return changed, err
}

func (s *SQLiteStore) UpdateScenarioScheduleIfRevisionAndLeaseHeld(schedule *ScenarioSchedule, expectedRevision int, leaseName, leaseOwnerID string) (bool, error) {
	var originalRevision int
	if schedule != nil {
		originalRevision = schedule.Revision
	}
	changed, err := s.withLeaseOwnerTx(leaseName, leaseOwnerID, func(tx *storeTx) (bool, error) {
		return updateScenarioScheduleIfRevisionWithExecutor(tx, schedule, expectedRevision)
	})
	if (err != nil || !changed) && schedule != nil {
		schedule.Revision = originalRevision
	}
	return changed, err
}

func (s *SQLiteStore) CreateScenarioScheduleIfAbsentAndLeaseTermHeld(schedule *ScenarioSchedule, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	var originalRevision int
	if schedule != nil {
		originalRevision = schedule.Revision
	}
	changed, err := s.withLeaseTermTx(leaseName, leaseOwnerID, leaseGeneration, func(tx *storeTx) (bool, error) {
		return createScenarioScheduleIfAbsentWithExecutor(tx, schedule)
	})
	if (err != nil || !changed) && schedule != nil {
		schedule.Revision = originalRevision
	}
	return changed, err
}

func (s *SQLiteStore) UpdateScenarioScheduleIfRevisionAndLeaseTermHeld(schedule *ScenarioSchedule, expectedRevision int, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	var originalRevision int
	if schedule != nil {
		originalRevision = schedule.Revision
	}
	changed, err := s.withLeaseTermTx(leaseName, leaseOwnerID, leaseGeneration, func(tx *storeTx) (bool, error) {
		return updateScenarioScheduleIfRevisionWithExecutor(tx, schedule, expectedRevision)
	})
	if (err != nil || !changed) && schedule != nil {
		schedule.Revision = originalRevision
	}
	return changed, err
}

func prepareScenarioSchedule(schedule *ScenarioSchedule) (string, string, string, string, string, error) {
	if schedule == nil {
		return "", "", "", "", "", errors.New("schedule is required")
	}
	if strings.TrimSpace(schedule.ID) == "" || strings.TrimSpace(schedule.ScenarioID) == "" {
		return "", "", "", "", "", errors.New("schedule id and scenario_id are required")
	}
	if strings.TrimSpace(schedule.Name) == "" || strings.TrimSpace(schedule.CronExpr) == "" {
		return "", "", "", "", "", errors.New("schedule name and cron_expr are required")
	}
	if schedule.CreatedAt.IsZero() {
		schedule.CreatedAt = time.Now()
	}
	if schedule.UpdatedAt.IsZero() {
		schedule.UpdatedAt = time.Now()
	}
	schedule.ProjectID = normalizeProjectID(schedule.ProjectID)
	if schedule.Revision < 1 {
		schedule.Revision = 1
	}
	governanceJSON, err := json.Marshal(schedule.Governance)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("marshal scenario schedule governance: %w", err)
	}
	blackoutJSON, err := json.Marshal(schedule.BlackoutWindows)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("marshal scenario schedule blackout windows: %w", err)
	}
	maintenanceJSON, err := json.Marshal(schedule.MaintenanceWindows)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("marshal scenario schedule maintenance windows: %w", err)
	}
	availabilityJSON, err := json.Marshal(schedule.AvailabilityWindows)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("marshal scenario schedule availability windows: %w", err)
	}
	analysisPolicySelectionsJSON, err := json.Marshal(schedule.AnalysisPolicySelections)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("marshal scenario schedule analysis policy selections: %w", err)
	}
	return string(governanceJSON), string(blackoutJSON), string(maintenanceJSON), string(availabilityJSON), string(analysisPolicySelectionsJSON), nil
}

// bindScenarioScheduleParent derives project ownership from the durable
// scenario graph, validates an optional release against that tenant, and rejects
// attempts to reuse an existing schedule ID under a different scenario. Parent
// self-updates acquire row locks in the surrounding transaction on both SQLite
// and PostgreSQL; deletion therefore cannot pass validation and orphan the child
// before the schedule write commits.
// ErrScheduleTimeslotInvalid refuses a scenario schedule whose timeslot is
// missing or is another project's reservation. The API answers it 400.
var ErrScheduleTimeslotInvalid = errors.New("invalid schedule timeslot")

func bindScenarioScheduleParent(executor testSaveExecutor, schedule *ScenarioSchedule) error {
	// Noted before the row lock below, which waits for an auto-scenario
	// delete holding the scenario: a scenario that existed then and is gone
	// once the lock is granted was deleted meanwhile
	// (ErrScenarioDeletedConcurrently, a 409), not a request naming a
	// scenario that never existed.
	use, err := noteScenarioUsesIn(executor, schedule.ScenarioID)
	if err != nil {
		return err
	}
	// The project goes first, as project delete locks it before the
	// project's scenarios: the schedule's project_id key would otherwise
	// key-share it while this writer holds the scenario row (a deadlock).
	// Under READ COMMITTED, a missing scenario can appear before the UPDATE,
	// or the same ID can be recreated in another project. Lock the observed
	// owner in the lookup itself and only update a scenario of that owner.
	ownerQuery := `SELECT project_id FROM scenarios WHERE id = ?`
	if tx, ok := executor.(*storeTx); ok && tx.dialect == storeDialectPostgres {
		ownerQuery = `SELECT p.id FROM scenarios s JOIN projects p ON p.id = s.project_id WHERE s.id = ? FOR KEY SHARE OF p`
	}
	var ownerProjectID string
	if err := executor.QueryRow(ownerQuery, schedule.ScenarioID).Scan(&ownerProjectID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return use.deletedOr(fmt.Errorf("scenario %q does not exist", schedule.ScenarioID))
		}
		return err
	}
	// The timeslot's reservation is read, and on PostgreSQL key-shared (the
	// lock the write's timeslot_id key takes), before the scenario row: run
	// delete locks its reservations FOR UPDATE before the auto scenario, so
	// key-sharing the reservation while holding the scenario would deadlock
	// with it. Its project is checked against the scenario's below.
	schedule.TimeslotID = strings.TrimSpace(schedule.TimeslotID)
	reservationProjectID, reservationFound := "", false
	if schedule.TimeslotID != "" {
		reservationQuery := `SELECT project_id FROM capacity_reservations WHERE id = ?`
		if tx, ok := executor.(*storeTx); ok && tx.dialect == storeDialectPostgres {
			reservationQuery += ` FOR KEY SHARE`
		}
		switch err := executor.QueryRow(reservationQuery, schedule.TimeslotID).Scan(&reservationProjectID); {
		case err == nil:
			reservationFound = true
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
	}
	// The last run is key-shared on PostgreSQL (the lock the write's
	// last_run_test_id key takes) before the scenario and schedule rows: run
	// writers lock their test row and then its parent schedule (occurrence
	// reconciliation on status changes, saves and deletes), so key-sharing
	// the run while holding the schedule row would deadlock with them. A
	// missing run is left to the foreign key on the write.
	if lastRunTestID := strings.TrimSpace(schedule.LastRunTestID); lastRunTestID != "" {
		if tx, ok := executor.(*storeTx); ok && tx.dialect == storeDialectPostgres {
			var one int
			if err := executor.QueryRow(`SELECT 1 FROM tests WHERE id = ? FOR KEY SHARE`, lastRunTestID).Scan(&one); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
	}
	lockedScenario, err := executor.Exec(`UPDATE scenarios SET updated_at = updated_at WHERE id = ? AND project_id = ?`, schedule.ScenarioID, ownerProjectID)
	if err != nil {
		return err
	}
	affected, err := lockedScenario.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return use.deletedOr(fmt.Errorf("scenario %q does not exist", schedule.ScenarioID))
	}
	var scenarioProjectID string
	if err := executor.QueryRow(`SELECT project_id FROM scenarios WHERE id = ?`, schedule.ScenarioID).Scan(&scenarioProjectID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("scenario %q does not exist", schedule.ScenarioID)
		}
		return err
	}
	schedule.ProjectID = normalizeProjectID(scenarioProjectID)
	schedule.ReleaseID = strings.TrimSpace(schedule.ReleaseID)
	if schedule.ReleaseID != "" {
		lockedRelease, err := executor.Exec(`UPDATE releases SET updated_at = updated_at WHERE id = ?`, schedule.ReleaseID)
		if err != nil {
			return err
		}
		affected, err := lockedRelease.RowsAffected()
		if err != nil {
			return err
		}
		if affected != 1 {
			return fmt.Errorf("release %q does not exist", schedule.ReleaseID)
		}
		var releaseProjectID, applicationProjectID string
		var archivedAt sql.NullTime
		if err := executor.QueryRow(`SELECT r.project_id, a.project_id, r.archived_at
			FROM releases r JOIN applications a ON a.id = r.application_id WHERE r.id = ?`, schedule.ReleaseID).
			Scan(&releaseProjectID, &applicationProjectID, &archivedAt); err != nil {
			return err
		}
		releaseProjectID = normalizeProjectID(releaseProjectID)
		applicationProjectID = normalizeProjectID(applicationProjectID)
		if releaseProjectID != applicationProjectID {
			return fmt.Errorf("release %q project does not match its application", schedule.ReleaseID)
		}
		if releaseProjectID != schedule.ProjectID {
			return fmt.Errorf("release %q does not belong to scenario project %q", schedule.ReleaseID, schedule.ProjectID)
		}
		if archivedAt.Valid {
			return fmt.Errorf("release %q is archived", schedule.ReleaseID)
		}
	}
	// The reservation must be the schedule's project's: timeslot_id is a NO
	// ACTION key, so a pointer into another project would block that
	// project's reservation and project deletes. One message for a missing
	// and a foreign reservation, so the answer does not reveal which.
	if schedule.TimeslotID != "" && (!reservationFound || normalizeProjectID(reservationProjectID) != schedule.ProjectID) {
		return fmt.Errorf("%w: timeslot %q is not a reservation of the schedule's project", ErrScheduleTimeslotInvalid, schedule.TimeslotID)
	}
	var existingScenarioID string
	if err := executor.QueryRow(`SELECT scenario_id FROM scenario_schedules WHERE id = ?`, schedule.ID).Scan(&existingScenarioID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if existingScenarioID != schedule.ScenarioID {
		return fmt.Errorf("scenario schedule %q belongs to scenario %q", schedule.ID, existingScenarioID)
	}
	return nil
}

func (s *SQLiteStore) GetScenarioSchedule(id string) (*ScenarioSchedule, error) {
	row := s.db.QueryRow(`SELECT id, scenario_id, project_id, COALESCE(revision, 1), name, cron_expr, COALESCE(timezone, ''), COALESCE(release_id, ''), COALESCE(timeslot_id, ''), COALESCE(run_name_template, ''), COALESCE(enabled, 1), COALESCE(approval_policy, ''), COALESCE(missed_run_policy, ''), COALESCE(conflict_summary, ''), COALESCE(next_required_action, ''), COALESCE(pending_approval_id, ''), COALESCE(owner_subject, ''), COALESCE(owner_display_name, ''), COALESCE(governance_json, ''), COALESCE(blackout_windows_json, ''), COALESCE(maintenance_windows_json, ''), COALESCE(availability_windows_json, ''), COALESCE(analysis_policy_selections_json, ''), COALESCE(last_run_test_id, ''), last_run_at, next_run_at, disabled_from, disabled_until, COALESCE(last_error, ''), created_at, updated_at FROM scenario_schedules WHERE id = ?`, id)
	return scanScenarioSchedule(row)
}

func (s *SQLiteStore) ListScenarioSchedules(scenarioID string) ([]*ScenarioSchedule, error) {
	rows, err := s.db.Query(`SELECT id, scenario_id, project_id, COALESCE(revision, 1), name, cron_expr, COALESCE(timezone, ''), COALESCE(release_id, ''), COALESCE(timeslot_id, ''), COALESCE(run_name_template, ''), COALESCE(enabled, 1), COALESCE(approval_policy, ''), COALESCE(missed_run_policy, ''), COALESCE(conflict_summary, ''), COALESCE(next_required_action, ''), COALESCE(pending_approval_id, ''), COALESCE(owner_subject, ''), COALESCE(owner_display_name, ''), COALESCE(governance_json, ''), COALESCE(blackout_windows_json, ''), COALESCE(maintenance_windows_json, ''), COALESCE(availability_windows_json, ''), COALESCE(analysis_policy_selections_json, ''), COALESCE(last_run_test_id, ''), last_run_at, next_run_at, disabled_from, disabled_until, COALESCE(last_error, ''), created_at, updated_at FROM scenario_schedules WHERE scenario_id = ? ORDER BY created_at ASC`, scenarioID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectScenarioSchedules(rows)
}

func (s *SQLiteStore) ListAllScenarioSchedules() ([]*ScenarioSchedule, error) {
	rows, err := s.db.Query(`SELECT id, scenario_id, project_id, COALESCE(revision, 1), name, cron_expr, COALESCE(timezone, ''), COALESCE(release_id, ''), COALESCE(timeslot_id, ''), COALESCE(run_name_template, ''), COALESCE(enabled, 1), COALESCE(approval_policy, ''), COALESCE(missed_run_policy, ''), COALESCE(conflict_summary, ''), COALESCE(next_required_action, ''), COALESCE(pending_approval_id, ''), COALESCE(owner_subject, ''), COALESCE(owner_display_name, ''), COALESCE(governance_json, ''), COALESCE(blackout_windows_json, ''), COALESCE(maintenance_windows_json, ''), COALESCE(availability_windows_json, ''), COALESCE(analysis_policy_selections_json, ''), COALESCE(last_run_test_id, ''), last_run_at, next_run_at, disabled_from, disabled_until, COALESCE(last_error, ''), created_at, updated_at FROM scenario_schedules ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectScenarioSchedules(rows)
}

func (s *SQLiteStore) DeleteScenarioSchedule(id string) error {
	result, err := s.DeleteScenarioScheduleGuarded(id)
	if err != nil {
		return err
	}
	if result == ScheduleDeleteBlockedByActiveOccurrence {
		return fmt.Errorf("scenario schedule has a nonterminal occurrence")
	}
	return nil
}

type scenarioScheduleDeleteExecutor interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

func deleteScenarioScheduleGuardedWithExecutor(executor scenarioScheduleDeleteExecutor, id string) (ScheduleDeleteResult, error) {
	return deleteScenarioScheduleGuardedIfRevisionWithExecutor(executor, id, 0)
}

func deleteScenarioScheduleGuardedIfRevisionWithExecutor(executor scenarioScheduleDeleteExecutor, id string, expectedRevision int) (ScheduleDeleteResult, error) {
	// The no-op write serializes this decision with occurrence inserts on SQLite
	// and establishes parent-row ownership before the status check on PostgreSQL.
	lockQuery := `UPDATE scenario_schedules SET updated_at = updated_at WHERE id = ?`
	lockArgs := []any{id}
	if expectedRevision > 0 {
		lockQuery += ` AND COALESCE(revision, 1) = ?`
		lockArgs = append(lockArgs, expectedRevision)
	}
	locked, err := executor.Exec(lockQuery, lockArgs...)
	if err != nil {
		return "", err
	}
	affected, err := locked.RowsAffected()
	if err != nil {
		return "", err
	}
	if affected == 0 {
		return ScheduleDeleteMissing, nil
	}
	var active int
	if err := executor.QueryRow(`SELECT COUNT(*) FROM scenario_schedule_occurrences
		WHERE schedule_id = ? AND LOWER(TRIM(COALESCE(status, ''))) NOT IN `+scheduleOccurrenceSettledIn, joinArgs([]any{id}, scheduleOccurrenceSettledArgs)...).Scan(&active); err != nil {
		return "", err
	}
	if active > 0 {
		return ScheduleDeleteBlockedByActiveOccurrence, nil
	}
	// Occurrences name approvals (approval_id), so they go first.
	if _, err := executor.Exec(`DELETE FROM scenario_schedule_occurrences WHERE schedule_id = ?`, id); err != nil {
		return "", err
	}
	if _, err := executor.Exec(`DELETE FROM scenario_schedule_approvals WHERE schedule_id = ?`, id); err != nil {
		return "", err
	}
	result, err := executor.Exec(`DELETE FROM scenario_schedules WHERE id = ?`, id)
	if err != nil {
		return "", err
	}
	affected, err = result.RowsAffected()
	if err != nil {
		return "", err
	}
	if affected != 1 {
		return ScheduleDeleteMissing, nil
	}
	// Every caller commits right after a deletion.
	if err := lockPostgresRevisionSingletonsBeforeCommit(executor); err != nil {
		return "", err
	}
	return ScheduleDeleteDeleted, nil
}

func (s *SQLiteStore) DeleteScenarioScheduleGuarded(id string) (ScheduleDeleteResult, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errors.New("scenario schedule id is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	result, err := deleteScenarioScheduleGuardedWithExecutor(tx, id)
	if err != nil {
		return "", err
	}
	if result != ScheduleDeleteDeleted {
		return result, nil
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return result, nil
}

// DeleteScenarioScheduleGuardedIfRevision removes a schedule only while the
// durable row still has the revision written by the caller. It is the rollback
// primitive for compatibility stores that cannot atomically commit a schedule
// and its approval. A revision mismatch is reported as missing to the optional
// caller; in either case no row is changed.
func (s *SQLiteStore) DeleteScenarioScheduleGuardedIfRevision(id string, expectedRevision int) (ScheduleDeleteResult, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errors.New("scenario schedule id is required")
	}
	if expectedRevision < 1 {
		return "", errors.New("expected scenario schedule revision must be positive")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	result, err := deleteScenarioScheduleGuardedIfRevisionWithExecutor(tx, id, expectedRevision)
	if err != nil {
		return "", err
	}
	if result != ScheduleDeleteDeleted {
		return result, nil
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return result, nil
}

func (s *SQLiteStore) DeleteScenarioScheduleGuardedIfLeaseTermHeld(id, leaseName, leaseOwnerID string, leaseGeneration uint64) (ScheduleDeleteResult, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errors.New("scenario schedule id is required")
	}
	var out ScheduleDeleteResult
	_, err := s.withLeaseTermTx(leaseName, leaseOwnerID, leaseGeneration, func(tx *storeTx) (bool, error) {
		result, err := deleteScenarioScheduleGuardedWithExecutor(tx, id)
		if err != nil {
			return false, err
		}
		out = result
		return result == ScheduleDeleteDeleted, nil
	})
	if err != nil {
		return "", err
	}
	return out, nil
}

const scenarioScheduleOccurrenceColumns = `id, schedule_id, scenario_id, project_id, COALESCE(schedule_revision, 1),
	COALESCE(revision, 1), COALESCE(transition_token, ''), planned_at, materialized_at, status,
	COALESCE(reason_code, ''), COALESCE(test_id, ''), COALESCE(approval_id, ''), COALESCE(conflict_summary, ''), created_at, updated_at
	FROM scenario_schedule_occurrences`

func (s *SQLiteStore) SaveScenarioScheduleOccurrence(occurrence *ScenarioScheduleOccurrence) error {
	var originalRevision int64
	var originalScheduleRevision int
	expectedRevision := int64(1)
	if occurrence != nil {
		originalRevision = occurrence.Revision
		originalScheduleRevision = occurrence.ScheduleRevision
		if occurrence.Revision > 0 {
			expectedRevision = occurrence.Revision
		}
	}
	created, err := s.CreateScenarioScheduleOccurrenceIfAbsent(occurrence)
	if err != nil || created {
		return err
	}
	if occurrence != nil {
		occurrence.Revision = expectedRevision
	}
	updated, err := s.CompareAndSwapScenarioScheduleOccurrence(occurrence, expectedRevision)
	if err != nil {
		if occurrence != nil {
			occurrence.Revision = originalRevision
			occurrence.ScheduleRevision = originalScheduleRevision
		}
		return err
	}
	if !updated {
		if occurrence != nil {
			occurrence.Revision = originalRevision
			occurrence.ScheduleRevision = originalScheduleRevision
		}
		return errors.New("scenario schedule occurrence changed or was deleted concurrently")
	}
	return nil
}

func prepareScenarioScheduleOccurrence(occurrence *ScenarioScheduleOccurrence) error {
	if occurrence == nil {
		return errors.New("schedule occurrence is required")
	}
	if strings.TrimSpace(occurrence.ID) == "" {
		return errors.New("schedule occurrence id is required")
	}
	if strings.TrimSpace(occurrence.ScheduleID) == "" {
		return errors.New("schedule occurrence schedule_id is required")
	}
	if occurrence.PlannedAt.IsZero() {
		return errors.New("schedule occurrence planned_at is required")
	}
	if err := rejectAllProjectsProjectID(occurrence.ProjectID); err != nil {
		return err
	}
	if strings.TrimSpace(occurrence.Status) == "" {
		return errors.New("schedule occurrence status is required")
	}
	if occurrence.CreatedAt.IsZero() {
		occurrence.CreatedAt = time.Now()
	}
	if occurrence.UpdatedAt.IsZero() {
		occurrence.UpdatedAt = time.Now()
	}
	occurrence.ProjectID = normalizeProjectID(occurrence.ProjectID)
	if occurrence.ScheduleRevision < 1 {
		occurrence.ScheduleRevision = 1
	}
	if occurrence.Revision < 1 {
		occurrence.Revision = 1
	}
	return nil
}

func (s *SQLiteStore) CreateScenarioScheduleOccurrenceIfAbsent(occurrence *ScenarioScheduleOccurrence) (bool, error) {
	return inPostgresWriteTxResult(s.db, func(e testSaveExecutor) (bool, error) {
		return createScenarioScheduleOccurrenceIfAbsentWithExecutor(e, occurrence)
	})
}

func createScenarioScheduleOccurrenceIfAbsentWithExecutor(executor testSaveExecutor, occurrence *ScenarioScheduleOccurrence) (bool, error) {
	var created bool
	err := inPostgresWriteTx(executor, func(executor testSaveExecutor) error {
		var err error
		created, err = createScenarioScheduleOccurrenceIfAbsentLocked(executor, occurrence)
		return err
	})
	return created, err
}

func createScenarioScheduleOccurrenceIfAbsentLocked(executor testSaveExecutor, occurrence *ScenarioScheduleOccurrence) (bool, error) {
	var originalRevision int64
	var originalScheduleRevision int
	if occurrence != nil {
		originalRevision = occurrence.Revision
		originalScheduleRevision = occurrence.ScheduleRevision
	}
	if err := bindScenarioScheduleOccurrenceParent(executor, occurrence); err != nil {
		return false, err
	}
	if err := prepareScenarioScheduleOccurrence(occurrence); err != nil {
		occurrence.Revision = originalRevision
		occurrence.ScheduleRevision = originalScheduleRevision
		return false, err
	}
	result, err := executor.Exec(`INSERT INTO scenario_schedule_occurrences (id, schedule_id, scenario_id, project_id, schedule_revision, revision, transition_token, planned_at, materialized_at, status, reason_code, test_id, approval_id, conflict_summary, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(schedule_id, planned_at) DO NOTHING`,
		occurrence.ID, occurrence.ScheduleID, occurrence.ScenarioID, occurrence.ProjectID, occurrence.ScheduleRevision,
		1, occurrence.TransitionToken, occurrence.PlannedAt, occurrence.MaterializedAt, occurrence.Status,
		occurrence.ReasonCode, nullableString(occurrence.TestID), nullableString(occurrence.ApprovalID), occurrence.ConflictSummary, occurrence.CreatedAt, occurrence.UpdatedAt)
	if err != nil {
		occurrence.Revision = originalRevision
		occurrence.ScheduleRevision = originalScheduleRevision
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected <= 0 {
		occurrence.Revision = originalRevision
		occurrence.ScheduleRevision = originalScheduleRevision
		return false, err
	}
	occurrence.Revision = 1
	return true, nil
}

// ClaimScenarioScheduleOccurrenceIfCurrent is the scheduler-only create path.
// The occurrence and the parent schedule predicate are evaluated by one SQL
// statement, so a stale sweep cannot claim work after a concurrent disable,
// reschedule, or revision change has already committed.
func (s *SQLiteStore) ClaimScenarioScheduleOccurrenceIfCurrent(occurrence *ScenarioScheduleOccurrence) (bool, error) {
	return inPostgresWriteTxResult(s.db, func(e testSaveExecutor) (bool, error) {
		return claimScenarioScheduleOccurrenceIfCurrentWithExecutor(e, occurrence)
	})
}

func claimScenarioScheduleOccurrenceIfCurrentWithExecutor(executor testSaveExecutor, occurrence *ScenarioScheduleOccurrence) (bool, error) {
	var claimed bool
	err := inPostgresWriteTx(executor, func(executor testSaveExecutor) error {
		var err error
		claimed, err = claimScenarioScheduleOccurrenceIfCurrentLocked(executor, occurrence)
		return err
	})
	return claimed, err
}

func claimScenarioScheduleOccurrenceIfCurrentLocked(executor testSaveExecutor, occurrence *ScenarioScheduleOccurrence) (bool, error) {
	var originalRevision int64
	var originalScheduleRevision int
	if occurrence != nil {
		originalRevision = occurrence.Revision
		originalScheduleRevision = occurrence.ScheduleRevision
	}
	if err := bindScenarioScheduleOccurrenceParent(executor, occurrence); err != nil {
		return false, err
	}
	if err := prepareScenarioScheduleOccurrence(occurrence); err != nil {
		occurrence.Revision = originalRevision
		occurrence.ScheduleRevision = originalScheduleRevision
		return false, err
	}
	result, err := executor.Exec(`INSERT INTO scenario_schedule_occurrences (id, schedule_id, scenario_id, project_id, schedule_revision, revision, transition_token, planned_at, materialized_at, status, reason_code, test_id, approval_id, conflict_summary, created_at, updated_at)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
		FROM scenario_schedules
		WHERE id = ?
			AND COALESCE(revision, 1) = ?
			AND COALESCE(enabled, 1) = ?
			AND next_run_at = ?
		ON CONFLICT(schedule_id, planned_at) DO NOTHING`,
		occurrence.ID, occurrence.ScheduleID, occurrence.ScenarioID, occurrence.ProjectID, occurrence.ScheduleRevision,
		1, occurrence.TransitionToken, occurrence.PlannedAt, occurrence.MaterializedAt, occurrence.Status,
		occurrence.ReasonCode, nullableString(occurrence.TestID), nullableString(occurrence.ApprovalID), occurrence.ConflictSummary, occurrence.CreatedAt, occurrence.UpdatedAt,
		occurrence.ScheduleID, occurrence.ScheduleRevision, true, occurrence.PlannedAt)
	if err != nil {
		occurrence.Revision = originalRevision
		occurrence.ScheduleRevision = originalScheduleRevision
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected <= 0 {
		occurrence.Revision = originalRevision
		occurrence.ScheduleRevision = originalScheduleRevision
		return false, err
	}
	occurrence.Revision = 1
	return true, nil
}

func (s *SQLiteStore) CreateScenarioScheduleOccurrenceIfAbsentAndLeaseTermHeld(occurrence *ScenarioScheduleOccurrence, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	var originalRevision int64
	var originalScheduleRevision int
	if occurrence != nil {
		originalRevision = occurrence.Revision
		originalScheduleRevision = occurrence.ScheduleRevision
	}
	changed, err := s.withLeaseTermTx(leaseName, leaseOwnerID, leaseGeneration, func(tx *storeTx) (bool, error) {
		return createScenarioScheduleOccurrenceIfAbsentWithExecutor(tx, occurrence)
	})
	if (err != nil || !changed) && occurrence != nil {
		occurrence.Revision = originalRevision
		occurrence.ScheduleRevision = originalScheduleRevision
	}
	return changed, err
}

func (s *SQLiteStore) ClaimScenarioScheduleOccurrenceIfCurrentAndLeaseTermHeld(occurrence *ScenarioScheduleOccurrence, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	var originalRevision int64
	var originalScheduleRevision int
	if occurrence != nil {
		originalRevision = occurrence.Revision
		originalScheduleRevision = occurrence.ScheduleRevision
	}
	changed, err := s.withLeaseTermTx(leaseName, leaseOwnerID, leaseGeneration, func(tx *storeTx) (bool, error) {
		return claimScenarioScheduleOccurrenceIfCurrentWithExecutor(tx, occurrence)
	})
	if (err != nil || !changed) && occurrence != nil {
		occurrence.Revision = originalRevision
		occurrence.ScheduleRevision = originalScheduleRevision
	}
	return changed, err
}

func (s *SQLiteStore) CompareAndSwapScenarioScheduleOccurrence(occurrence *ScenarioScheduleOccurrence, expectedRevision int64) (bool, error) {
	return inPostgresWriteTxResult(s.db, func(e testSaveExecutor) (bool, error) {
		return compareAndSwapScenarioScheduleOccurrenceWithExecutor(e, occurrence, expectedRevision)
	})
}

func compareAndSwapScenarioScheduleOccurrenceWithExecutor(executor testSaveExecutor, occurrence *ScenarioScheduleOccurrence, expectedRevision int64) (bool, error) {
	var originalRevision int64
	var originalScheduleRevision int
	if occurrence != nil {
		originalRevision = occurrence.Revision
		originalScheduleRevision = occurrence.ScheduleRevision
	}
	if expectedRevision < 1 {
		return false, errors.New("scenario schedule occurrence expected revision must be positive")
	}
	if err := bindScenarioScheduleOccurrenceParent(executor, occurrence); err != nil {
		return false, err
	}
	if err := prepareScenarioScheduleOccurrence(occurrence); err != nil {
		occurrence.Revision = originalRevision
		occurrence.ScheduleRevision = originalScheduleRevision
		return false, err
	}
	result, err := executor.Exec(`UPDATE scenario_schedule_occurrences SET
		materialized_at=?, status=?, reason_code=?, test_id=?, approval_id=?, conflict_summary=?, transition_token=?, revision=revision+1, updated_at=?
		WHERE id=? AND schedule_id=? AND planned_at=? AND COALESCE(revision, 1)=?`,
		occurrence.MaterializedAt, occurrence.Status, occurrence.ReasonCode, nullableString(occurrence.TestID), nullableString(occurrence.ApprovalID),
		occurrence.ConflictSummary, occurrence.TransitionToken, occurrence.UpdatedAt, occurrence.ID, occurrence.ScheduleID, occurrence.PlannedAt, expectedRevision)
	if err != nil {
		occurrence.Revision = originalRevision
		occurrence.ScheduleRevision = originalScheduleRevision
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		occurrence.Revision = originalRevision
		occurrence.ScheduleRevision = originalScheduleRevision
		return false, err
	}
	occurrence.Revision = expectedRevision + 1
	return true, nil
}

func (s *SQLiteStore) CompareAndSwapScenarioScheduleOccurrenceIfLeaseTermHeld(occurrence *ScenarioScheduleOccurrence, expectedRevision int64, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	var originalRevision int64
	var originalScheduleRevision int
	if occurrence != nil {
		originalRevision = occurrence.Revision
		originalScheduleRevision = occurrence.ScheduleRevision
	}
	changed, err := s.withLeaseTermTx(leaseName, leaseOwnerID, leaseGeneration, func(tx *storeTx) (bool, error) {
		return compareAndSwapScenarioScheduleOccurrenceWithExecutor(tx, occurrence, expectedRevision)
	})
	if (err != nil || !changed) && occurrence != nil {
		occurrence.Revision = originalRevision
		occurrence.ScheduleRevision = originalScheduleRevision
	}
	return changed, err
}

// ResolveScenarioScheduleOccurrenceIfLeaseTermHeld atomically changes an
// operator-blocked occurrence and its parent schedule. Keeping both CAS writes
// in the execution-lease transaction closes the crash window where a resolved
// occurrence could be left unreachable behind a future next_run_at.
func (s *SQLiteStore) ResolveScenarioScheduleOccurrenceIfLeaseTermHeld(occurrence *ScenarioScheduleOccurrence, expectedOccurrenceRevision int64, schedule *ScenarioSchedule, expectedScheduleRevision int, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	var originalScheduleRevision int
	if schedule != nil {
		originalScheduleRevision = schedule.Revision
	}
	var originalOccurrenceRevision int64
	var originalOccurrenceScheduleRevision int
	if occurrence != nil {
		originalOccurrenceRevision = occurrence.Revision
		originalOccurrenceScheduleRevision = occurrence.ScheduleRevision
	}
	changed, err := s.withLeaseTermTx(leaseName, leaseOwnerID, leaseGeneration, func(tx *storeTx) (bool, error) {
		updated, err := updateScenarioScheduleIfRevisionWithExecutor(tx, schedule, expectedScheduleRevision)
		if err != nil || !updated {
			return updated, err
		}
		return compareAndSwapScenarioScheduleOccurrenceWithExecutor(tx, occurrence, expectedOccurrenceRevision)
	})
	if err != nil || !changed {
		if schedule != nil {
			schedule.Revision = originalScheduleRevision
		}
		if occurrence != nil {
			occurrence.Revision = originalOccurrenceRevision
			occurrence.ScheduleRevision = originalOccurrenceScheduleRevision
		}
	}
	return changed, err
}

func (s *SQLiteStore) ResolveScenarioScheduleOccurrence(occurrence *ScenarioScheduleOccurrence, expectedOccurrenceRevision int64, schedule *ScenarioSchedule, expectedScheduleRevision int) (bool, error) {
	var originalScheduleRevision int
	if schedule != nil {
		originalScheduleRevision = schedule.Revision
	}
	var originalOccurrenceRevision int64
	var originalOccurrenceScheduleRevision int
	if occurrence != nil {
		originalOccurrenceRevision = occurrence.Revision
		originalOccurrenceScheduleRevision = occurrence.ScheduleRevision
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	updated, err := updateScenarioScheduleIfRevisionWithExecutor(tx, schedule, expectedScheduleRevision)
	if err == nil && updated {
		updated, err = compareAndSwapScenarioScheduleOccurrenceWithExecutor(tx, occurrence, expectedOccurrenceRevision)
	}
	if err != nil || !updated {
		if schedule != nil {
			schedule.Revision = originalScheduleRevision
		}
		if occurrence != nil {
			occurrence.Revision = originalOccurrenceRevision
			occurrence.ScheduleRevision = originalOccurrenceScheduleRevision
		}
		return updated, err
	}
	if err := tx.Commit(); err != nil {
		if schedule != nil {
			schedule.Revision = originalScheduleRevision
		}
		if occurrence != nil {
			occurrence.Revision = originalOccurrenceRevision
			occurrence.ScheduleRevision = originalOccurrenceScheduleRevision
		}
		return false, err
	}
	return true, nil
}

func (s *SQLiteStore) SaveScenarioScheduleOccurrenceIfLeaseHeld(occurrence *ScenarioScheduleOccurrence, leaseName, leaseOwnerID string) (bool, error) {
	var originalRevision int64
	var originalScheduleRevision int
	if occurrence != nil {
		originalRevision = occurrence.Revision
		originalScheduleRevision = occurrence.ScheduleRevision
	}
	changed, err := s.withLeaseOwnerTx(leaseName, leaseOwnerID, func(tx *storeTx) (bool, error) {
		expectedRevision := int64(1)
		if occurrence != nil && occurrence.Revision > 0 {
			expectedRevision = occurrence.Revision
		}
		created, err := createScenarioScheduleOccurrenceIfAbsentWithExecutor(tx, occurrence)
		if err != nil {
			return false, err
		}
		if !created {
			if occurrence != nil {
				occurrence.Revision = expectedRevision
			}
			return compareAndSwapScenarioScheduleOccurrenceWithExecutor(tx, occurrence, expectedRevision)
		}
		return true, nil
	})
	if (err != nil || !changed) && occurrence != nil {
		occurrence.Revision = originalRevision
		occurrence.ScheduleRevision = originalScheduleRevision
	}
	return changed, err
}

func (s *SQLiteStore) GetScenarioScheduleOccurrence(id string) (*ScenarioScheduleOccurrence, error) {
	row := s.db.QueryRow(`SELECT `+scenarioScheduleOccurrenceColumns+` WHERE id = ?`, id)
	return scanScenarioScheduleOccurrence(row)
}

func (s *SQLiteStore) GetScenarioScheduleOccurrenceByScheduleAndPlannedAt(scheduleID string, plannedAt time.Time) (*ScenarioScheduleOccurrence, error) {
	row := s.db.QueryRow(`SELECT `+scenarioScheduleOccurrenceColumns+` WHERE schedule_id = ? AND planned_at = ?`, scheduleID, plannedAt)
	occurrence, err := scanScenarioScheduleOccurrence(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return occurrence, err
}

// GetScenarioScheduleOccurrenceByTestID resolves the durable calendar identity
// used by test-lifecycle reconciliation. The schema permits legacy rows without
// a test ID, so test_id is indexed but not unique; fail closed if corrupt data
// associates one globally unique test with more than one occurrence.
func (s *SQLiteStore) GetScenarioScheduleOccurrenceByTestID(testID string) (*ScenarioScheduleOccurrence, error) {
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT `+scenarioScheduleOccurrenceColumns+` WHERE test_id = ? ORDER BY planned_at DESC LIMIT 2`, testID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var occurrence *ScenarioScheduleOccurrence
	for rows.Next() {
		current, err := scanScenarioScheduleOccurrence(rows)
		if err != nil {
			return nil, err
		}
		if occurrence != nil {
			return nil, fmt.Errorf("%w: test %q", ErrScenarioScheduleOccurrenceCorrelationAmbiguous, testID)
		}
		occurrence = current
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return occurrence, nil
}

func (s *SQLiteStore) ListScenarioScheduleOccurrences(scheduleID string) ([]*ScenarioScheduleOccurrence, error) {
	return s.listScenarioScheduleOccurrencesPage(scheduleID, 0, 0)
}

// ListScenarioScheduleOccurrencesPage bounds schedule history reads exposed by
// the controller API. The unpaged method remains available for internal
// recovery paths that intentionally need the complete history.
func (s *SQLiteStore) ListScenarioScheduleOccurrencesPage(scheduleID string, limit, offset int) ([]*ScenarioScheduleOccurrence, error) {
	if limit <= 0 {
		return []*ScenarioScheduleOccurrence{}, nil
	}
	if offset < 0 {
		offset = 0
	}
	return s.listScenarioScheduleOccurrencesPage(scheduleID, limit, offset)
}

func (s *SQLiteStore) listScenarioScheduleOccurrencesPage(scheduleID string, limit, offset int) ([]*ScenarioScheduleOccurrence, error) {
	query := `SELECT ` + scenarioScheduleOccurrenceColumns + ` WHERE schedule_id = ? ORDER BY planned_at DESC`
	args := []any{scheduleID}
	if limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		args = append(args, limit, offset)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectScenarioScheduleOccurrences(rows)
}

func (s *SQLiteStore) LatestScenarioScheduleOccurrence(scheduleID string) (*ScenarioScheduleOccurrence, error) {
	row := s.db.QueryRow(`SELECT `+scenarioScheduleOccurrenceColumns+` WHERE schedule_id = ? ORDER BY planned_at DESC LIMIT 1`, scheduleID)
	occurrence, err := scanScenarioScheduleOccurrence(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return occurrence, err
}

func (s *SQLiteStore) ListAllScenarioScheduleOccurrences() ([]*ScenarioScheduleOccurrence, error) {
	rows, err := s.db.Query(`SELECT ` + scenarioScheduleOccurrenceColumns + ` ORDER BY planned_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectScenarioScheduleOccurrences(rows)
}

// DeleteTerminalScenarioScheduleOccurrencesBefore prunes one bounded batch of
// old scheduler history. The parent-schedule check preserves the occurrence
// currently named by next_run_at even if a malformed or partially reconciled
// row already carries a terminal-looking status.
func (s *SQLiteStore) DeleteTerminalScenarioScheduleOccurrencesBefore(cutoff time.Time, limit int) (int64, error) {
	limit = boundedScheduleOccurrenceDeleteLimit(limit)
	if limit == 0 || cutoff.IsZero() {
		return 0, nil
	}
	result, err := s.db.Exec(`DELETE FROM scenario_schedule_occurrences
		WHERE id IN (
			SELECT occurrence.id
			FROM scenario_schedule_occurrences occurrence
			JOIN scenario_schedules schedule ON schedule.id = occurrence.schedule_id
			WHERE occurrence.planned_at < ?
			  AND LOWER(TRIM(COALESCE(occurrence.status, ''))) IN `+scheduleOccurrenceSettledIn+`
			  AND (schedule.next_run_at IS NULL OR schedule.next_run_at > occurrence.planned_at)
			ORDER BY occurrence.planned_at ASC, occurrence.id ASC
			LIMIT ?
		)`, joinArgs([]any{cutoff.UTC()}, scheduleOccurrenceSettledArgs, []any{limit})...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func boundedScheduleOccurrenceDeleteLimit(limit int) int {
	if limit <= 0 {
		return 0
	}
	if limit > 1000 {
		return 1000
	}
	return limit
}

// CountScenarioScheduleOccurrencesByStatus keeps schedule-health reads bounded
// regardless of retained history size.
func (s *SQLiteStore) CountScenarioScheduleOccurrencesByStatus() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT status, COUNT(*) FROM scenario_schedule_occurrences GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, err
		}
		counts[status] = count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return counts, nil
}

func (s *SQLiteStore) ListScenarioScheduleOccurrencesByTimeRange(projectID string, from time.Time, to time.Time) ([]*ScenarioScheduleOccurrence, error) {
	projectFilter, allProjects, err := resolveListProjectScope(projectID)
	if err != nil {
		return nil, err
	}
	query := `SELECT ` + scenarioScheduleOccurrenceColumns + ` WHERE planned_at >= ? AND planned_at < ?`
	args := []any{from.UTC(), to.UTC()}
	if !allProjects {
		query += ` AND project_id = ?`
		args = append(args, normalizeProjectID(projectFilter))
	}
	query += ` ORDER BY planned_at DESC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectScenarioScheduleOccurrences(rows)
}

func (s *SQLiteStore) DeleteScenarioScheduleOccurrence(id string) error {
	result, err := s.DeleteScenarioScheduleOccurrenceGuarded(id)
	if err != nil {
		return err
	}
	if result == ScheduleOccurrenceDeleteBlockedByStatus {
		return fmt.Errorf("scenario schedule occurrence is not terminal")
	}
	return nil
}

func (s *SQLiteStore) DeleteScenarioScheduleOccurrenceGuarded(id string) (ScheduleOccurrenceDeleteResult, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errors.New("scenario schedule occurrence id is required")
	}
	result, err := s.db.Exec(`DELETE FROM scenario_schedule_occurrences
		WHERE id = ?
		  AND LOWER(TRIM(COALESCE(status, ''))) IN `+scheduleOccurrenceSettledIn+`
		  AND EXISTS (
			SELECT 1 FROM scenario_schedules s
			WHERE s.id = scenario_schedule_occurrences.schedule_id
			  AND (s.next_run_at IS NULL OR s.next_run_at > scenario_schedule_occurrences.planned_at)
		  )`, joinArgs([]any{id}, scheduleOccurrenceSettledArgs)...)
	if err != nil {
		return "", err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if affected == 1 {
		return ScheduleOccurrenceDeleteDeleted, nil
	}
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM scenario_schedule_occurrences WHERE id = ?`, id).Scan(&exists); err != nil {
		return "", err
	}
	if exists == 0 {
		return ScheduleOccurrenceDeleteMissing, nil
	}
	return ScheduleOccurrenceDeleteBlockedByStatus, nil
}

func (s *SQLiteStore) SaveScenarioScheduleApproval(approval *ScenarioScheduleApproval) error {
	var originalScheduleRevision int
	if approval != nil {
		originalScheduleRevision = approval.ScheduleRevision
	}
	err := inPostgresWriteTx(s.db, func(executor testSaveExecutor) error {
		return saveScenarioScheduleApprovalRow(executor, approval, originalScheduleRevision)
	})
	if err != nil && approval != nil {
		approval.ScheduleRevision = originalScheduleRevision
	}
	return err
}

func saveScenarioScheduleApprovalRow(executor testSaveExecutor, approval *ScenarioScheduleApproval, originalScheduleRevision int) error {
	if err := bindScenarioScheduleApprovalParent(executor, approval); err != nil {
		return err
	}
	if err := prepareScenarioScheduleApproval(approval); err != nil {
		approval.ScheduleRevision = originalScheduleRevision
		return err
	}
	result, err := executor.Exec(`INSERT INTO scenario_schedule_approvals (id, schedule_id, scenario_id, project_id, schedule_revision, policy, status, requested_by, requested_at, resolved_by, resolved_at, decision_reason, required_role, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET schedule_revision=excluded.schedule_revision, policy=excluded.policy, status=excluded.status,
		requested_by=excluded.requested_by, requested_at=excluded.requested_at, resolved_by=excluded.resolved_by,
		resolved_at=excluded.resolved_at, decision_reason=excluded.decision_reason, required_role=excluded.required_role,
		updated_at=excluded.updated_at
		WHERE scenario_schedule_approvals.schedule_id=excluded.schedule_id
			AND scenario_schedule_approvals.scenario_id=excluded.scenario_id
			AND scenario_schedule_approvals.project_id=excluded.project_id`,
		approval.ID, approval.ScheduleID, approval.ScenarioID, approval.ProjectID, approval.ScheduleRevision, approval.Policy, approval.Status, approval.RequestedBy, approval.RequestedAt, approval.ResolvedBy, approval.ResolvedAt, approval.DecisionReason, approval.RequiredRole, approval.CreatedAt, approval.UpdatedAt)
	if err != nil {
		approval.ScheduleRevision = originalScheduleRevision
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		approval.ScheduleRevision = originalScheduleRevision
		return err
	}
	if affected != 1 {
		approval.ScheduleRevision = originalScheduleRevision
		return errors.New("schedule approval belongs to another schedule")
	}
	return nil
}

func prepareScenarioScheduleApproval(approval *ScenarioScheduleApproval) error {
	if approval == nil {
		return errors.New("schedule approval is required")
	}
	if strings.TrimSpace(approval.ID) == "" {
		return errors.New("schedule approval id is required")
	}
	if strings.TrimSpace(approval.ScheduleID) == "" {
		return errors.New("schedule approval schedule_id is required")
	}
	if strings.TrimSpace(approval.Policy) == "" {
		return errors.New("schedule approval policy is required")
	}
	if strings.TrimSpace(approval.Status) == "" {
		return errors.New("schedule approval status is required")
	}
	if approval.RequestedAt.IsZero() {
		approval.RequestedAt = time.Now()
	}
	if approval.CreatedAt.IsZero() {
		approval.CreatedAt = time.Now()
	}
	if approval.UpdatedAt.IsZero() {
		approval.UpdatedAt = time.Now()
	}
	approval.ProjectID = normalizeProjectID(approval.ProjectID)
	if approval.ScheduleRevision < 1 {
		approval.ScheduleRevision = 1
	}
	return nil
}

func bindScenarioScheduleOccurrenceParent(executor testSaveExecutor, occurrence *ScenarioScheduleOccurrence) error {
	if occurrence == nil {
		return errors.New("schedule occurrence is required")
	}
	var scenarioID, projectID string
	var scheduleRevision int
	if err := executor.QueryRow(`SELECT scenario_id, project_id, COALESCE(revision, 1) FROM scenario_schedules WHERE id = ?`, occurrence.ScheduleID).
		Scan(&scenarioID, &projectID, &scheduleRevision); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("scenario schedule %q does not exist", occurrence.ScheduleID)
		}
		return err
	}
	occurrence.ScenarioID = scenarioID
	occurrence.ProjectID = normalizeProjectID(projectID)
	if err := keyShareOwningProjectFirst(executor, occurrence.ProjectID); err != nil {
		return err
	}
	if occurrence.ScheduleRevision < 1 {
		occurrence.ScheduleRevision = scheduleRevision
	}
	return nil
}

func bindScenarioScheduleApprovalParent(executor testSaveExecutor, approval *ScenarioScheduleApproval) error {
	if approval == nil {
		return errors.New("schedule approval is required")
	}
	var scenarioID, projectID string
	var scheduleRevision int
	if err := executor.QueryRow(`SELECT scenario_id, project_id, COALESCE(revision, 1) FROM scenario_schedules WHERE id = ?`, approval.ScheduleID).
		Scan(&scenarioID, &projectID, &scheduleRevision); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("scenario schedule %q does not exist", approval.ScheduleID)
		}
		return err
	}
	approval.ScenarioID = scenarioID
	approval.ProjectID = normalizeProjectID(projectID)
	if err := keyShareOwningProjectFirst(executor, approval.ProjectID); err != nil {
		return err
	}
	if approval.ScheduleRevision < 1 {
		approval.ScheduleRevision = scheduleRevision
	}
	return nil
}

func (s *SQLiteStore) GetScenarioScheduleApproval(id string) (*ScenarioScheduleApproval, error) {
	row := s.db.QueryRow(`SELECT id, schedule_id, scenario_id, project_id, COALESCE(schedule_revision, 1), policy, status, COALESCE(requested_by, ''), requested_at, COALESCE(resolved_by, ''), resolved_at, COALESCE(decision_reason, ''), COALESCE(required_role, ''), created_at, updated_at FROM scenario_schedule_approvals WHERE id = ?`, id)
	return scanScenarioScheduleApproval(row)
}

func (s *SQLiteStore) ListScenarioScheduleApprovals(scheduleID string) ([]*ScenarioScheduleApproval, error) {
	return s.listScenarioScheduleApprovalsPage(scheduleID, 0, 0)
}

// ListScenarioScheduleApprovalsPage bounds the durable approval history read.
func (s *SQLiteStore) ListScenarioScheduleApprovalsPage(scheduleID string, limit, offset int) ([]*ScenarioScheduleApproval, error) {
	if limit <= 0 {
		return []*ScenarioScheduleApproval{}, nil
	}
	if offset < 0 {
		offset = 0
	}
	return s.listScenarioScheduleApprovalsPage(scheduleID, limit, offset)
}

func (s *SQLiteStore) listScenarioScheduleApprovalsPage(scheduleID string, limit, offset int) ([]*ScenarioScheduleApproval, error) {
	query := `SELECT id, schedule_id, scenario_id, project_id, COALESCE(schedule_revision, 1), policy, status, COALESCE(requested_by, ''), requested_at, COALESCE(resolved_by, ''), resolved_at, COALESCE(decision_reason, ''), COALESCE(required_role, ''), created_at, updated_at FROM scenario_schedule_approvals WHERE schedule_id = ? ORDER BY requested_at DESC`
	args := []any{scheduleID}
	if limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		args = append(args, limit, offset)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectScenarioScheduleApprovals(rows)
}

// ResolveScenarioScheduleApproval atomically resolves a still-pending approval
// and applies its corresponding schedule state. Competing approve/reject calls
// cannot both succeed, and neither row can be committed without the other.
func (s *SQLiteStore) ResolveScenarioScheduleApproval(approval *ScenarioScheduleApproval, schedule *ScenarioSchedule, expectedScheduleRevision int) (bool, error) {
	if approval == nil || schedule == nil {
		return false, errors.New("approval and schedule are required")
	}
	if approval.ID == "" || approval.ScheduleID == "" || schedule.ID != approval.ScheduleID {
		return false, errors.New("approval and schedule identifiers do not match")
	}
	if approval.Status != "approved" && approval.Status != "rejected" {
		return false, errors.New("approval status must be approved or rejected")
	}
	if expectedScheduleRevision < 1 {
		return false, errors.New("expected scenario schedule revision must be positive")
	}
	nextScheduleRevision := expectedScheduleRevision + 1
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE scenario_schedule_approvals SET status=?, resolved_by=?, resolved_at=?, decision_reason=?, updated_at=? WHERE id=? AND schedule_id=? AND status='pending'`,
		approval.Status, approval.ResolvedBy, approval.ResolvedAt, approval.DecisionReason, approval.UpdatedAt, approval.ID, approval.ScheduleID)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected != 1 {
		return false, nil
	}
	result, err = tx.Exec(`UPDATE scenario_schedules SET revision=?, pending_approval_id=?, next_required_action=?, last_error=?, updated_at=? WHERE id=? AND COALESCE(revision, 1)=? AND pending_approval_id=?`,
		nextScheduleRevision, nullableString(schedule.PendingApprovalID), schedule.NextRequiredAction, schedule.LastError, schedule.UpdatedAt, schedule.ID, expectedScheduleRevision, approval.ID)
	if err != nil {
		return false, err
	}
	affected, err = result.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected != 1 {
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	schedule.Revision = nextScheduleRevision
	return true, nil
}

func (s *SQLiteStore) TryAcquireSchedulerLease(name string, ownerID string, _ time.Time, ttl time.Duration) (bool, error) {
	acquired, _, err := s.TryAcquireSchedulerLeaseTerm(name, ownerID, time.Time{}, ttl)
	return acquired, err
}

// TryAcquireSchedulerLeaseWithGeneration acquires or renews a scheduler lease
// and returns its durable fencing generation. The generation advances only
// when ownership moves to a different owner token; ordinary renewals by the
// same owner preserve both the generation and original acquisition time.
//
// ReleaseSchedulerLease deliberately expires rather than deletes the row so a
// later owner cannot restart the fencing sequence at one.
func (s *SQLiteStore) TryAcquireSchedulerLeaseWithGeneration(name string, ownerID string, _ time.Time, ttl time.Duration) (bool, uint64, error) {
	acquired, lease, err := s.TryAcquireSchedulerLeaseTerm(name, ownerID, time.Time{}, ttl)
	if err != nil || !acquired || lease == nil {
		return acquired, 0, err
	}
	return true, lease.Generation, nil
}

// TryAcquireSchedulerLeaseTerm returns the complete lease term read in the same
// transaction as acquisition. The owner and generation form an atomic fencing
// term; timestamps remain useful database metadata, while callers maintain a
// conservative request-anchored deadline in their own monotonic clock domain.
func (s *SQLiteStore) TryAcquireSchedulerLeaseTerm(name string, ownerID string, now time.Time, ttl time.Duration) (bool, *SchedulerLease, error) {
	return s.TryAcquireSchedulerLeaseTermContext(context.Background(), name, ownerID, now, ttl)
}

// WorkerExecutionLeasePrefix identifies worker-slot scheduler leases
// (`controller-execution-slot-<N>`, N >= 1). Slot 0 keeps ExecutionLeaseName.
const WorkerExecutionLeasePrefix = "controller-execution-slot-"

// ExecutionLeaseNameForSlot returns the durable scheduler lease name for slot.
func ExecutionLeaseNameForSlot(slot int) (string, error) {
	if slot < 0 {
		return "", fmt.Errorf("execution slot must be non-negative, got %d", slot)
	}
	if slot == 0 {
		return ExecutionLeaseName, nil
	}
	return fmt.Sprintf("%s%d", WorkerExecutionLeasePrefix, slot), nil
}

// ExecutionSlotForLeaseName returns the execution slot for canonical execution
// lease names (`controller-execution-leader` -> 0,
// `controller-execution-slot-<N>` -> N >= 1). Non-execution lease names return ok=false.
func ExecutionSlotForLeaseName(name string) (int, bool) {
	name = strings.TrimSpace(name)
	if name == ExecutionLeaseName {
		return 0, true
	}
	if !strings.HasPrefix(name, WorkerExecutionLeasePrefix) {
		return 0, false
	}
	suffix := strings.TrimPrefix(name, WorkerExecutionLeasePrefix)
	if suffix == "" || suffix[0] < '1' || suffix[0] > '9' {
		return 0, false
	}
	for i := 1; i < len(suffix); i++ {
		if suffix[i] < '0' || suffix[i] > '9' {
			return 0, false
		}
	}
	slot, err := strconv.Atoi(suffix)
	if err != nil || slot < 1 {
		return 0, false
	}
	return slot, true
}

func resolveFencedExecutionSlot(leaseName string) (int, error) {
	return resolveFencedExecutionSlotForMode(leaseName, runningUnderGoTest())
}

func resolveFencedExecutionSlotForMode(leaseName string, allowTestSyntheticSlotZero bool) (int, error) {
	leaseName = strings.TrimSpace(leaseName)
	if leaseName == "" {
		return 0, errors.New("scheduler lease name is required")
	}
	if slot, ok := ExecutionSlotForLeaseName(leaseName); ok {
		return slot, nil
	}
	if strings.HasPrefix(leaseName, WorkerExecutionLeasePrefix) ||
		leaseName == "scenario-scheduler" ||
		strings.HasPrefix(leaseName, "secret-reference-mutation/") ||
		!allowTestSyntheticSlotZero {
		return 0, fmt.Errorf("invalid execution lease name %q", leaseName)
	}
	return 0, nil
}

// maxLeaseGeneration is the largest generation a lease row can reach; a
// takeover beyond it is refused as exhausted.
const maxLeaseGeneration = int64(^uint64(0) >> 1)

// TryAcquireSchedulerLeaseTermContext is TryAcquireSchedulerLeaseTerm bounded
// by ctx: a renewal that cannot reach the lease row before ctx ends gives up
// instead of waiting without limit (HA-19, R-01). On PostgreSQL the server
// also abandons the row lock wait, a margin before that deadline
// (postgresLeaseLockBudget), so on a link faster than the margin a renewal
// the caller gave up on does not land later.
func (s *SQLiteStore) TryAcquireSchedulerLeaseTermContext(ctx context.Context, name string, ownerID string, _ time.Time, ttl time.Duration) (bool, *SchedulerLease, error) {
	name = strings.TrimSpace(name)
	ownerID = strings.TrimSpace(ownerID)
	if name == "" {
		return false, nil, errors.New("scheduler lease name is required")
	}
	if ownerID == "" {
		return false, nil, errors.New("scheduler lease owner_id is required")
	}
	if ttl <= 0 {
		return false, nil, errors.New("scheduler lease ttl must be positive")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if s.db.dialect == storeDialectPostgres {
		acquired, lease, err := s.tryAcquireSchedulerLeaseTermPostgres(ctx, name, ownerID, ttl)
		if err != nil && ctx.Err() != nil {
			s.db.markLeaseCallGivenUp(name)
		}
		return acquired, lease, err
	}
	return s.tryAcquireSchedulerLeaseTermSQLite(ctx, name, ownerID, ttl)
}

// markLeaseCallGivenUp records, for the reserved execution lease pool, a
// lease call that ran out of time. That call's own connection is already
// discarded (pgx closes a connection whose statement its context
// interrupted, and database/sql drops it). The pool's other connections are
// kept: each one taken by a later call is first checked within that call's
// connect bound (leaseConnector.checkPooled), so a connection left dead by a
// failover is discarded before the caller's retry (the execution leader
// retries a renewal attempt given up at its bound once, with the rest of its
// term) can hang on it, while a healthy one, on a database that is only slow
// or refuses new connections (max_connections), stays the retry's. Other
// pools and SQLite are left alone.
func (db *storeDB) markLeaseCallGivenUp(name string) {
	if db == nil || db.leaseDB == nil || db.leaseDB.leaseConnector == nil {
		return
	}
	if _, isExecutionLease := ExecutionSlotForLeaseName(name); !isExecutionLease {
		return
	}
	db.leaseDB.leaseConnector.markGivenUp()
}

// postgresSchedulerLeaseUpsert acquires or renews the lease in one autocommit
// statement, so the row lock it takes is held for the statement's own
// execution and never across a client round trip. Every timestamp of an
// existing row comes from clock_timestamp() evaluated after the row lock is
// granted (ON CONFLICT's WHERE and SET run on the locked row), so a renewal
// that waited for the lock starts its term when it is applied, not when it
// was sent. Before the insert can wait for the row, the source subquery's
// WHERE sets this statement's lock_timeout to the caller's deadline, never
// above an operator-configured lock_timeout, and leaves it unchanged when
// the caller has no deadline. The last parameter is the owner the caller's
// plain read found: an existing row is updated only while it still names that
// owner, so the owner the row named before a successful acquisition is known
// exactly (SchedulerLease.PreviousOwnerID). A row that changed hands since the
// read is not acquired; the next attempt reads it again. The last column
// returned, statement_timestamp(), is when the server received the statement:
// updated_at less it is how long the statement waited, mostly for the row
// lock (SchedulerLease.LockWait).
const postgresSchedulerLeaseUpsert = `INSERT INTO scheduler_leases (name, owner_id, generation, acquired_at, expires_at, updated_at)
SELECT ?, ?,
	CASE
		WHEN CAST(? AS TEXT) LIKE 'controller-execution-slot-%'
			THEN GREATEST(1, COALESCE((SELECT MAX(generation) FROM scheduler_leases WHERE name = 'controller-execution-leader' OR name LIKE 'controller-execution-slot-%'), 0) + 1)
		ELSE 1
	END,
	lease_clock.now, lease_clock.now + CAST(? AS BIGINT) * INTERVAL '1 microsecond', lease_clock.now
FROM (SELECT clock_timestamp() AS now) AS lease_clock
WHERE set_config('apexload.slot_aware', '1', true) = '1'
	AND set_config('lock_timeout', (
	SELECT CASE
		WHEN CAST(? AS BIGINT) <= 0 THEN current_setting('lock_timeout')
		WHEN CAST(setting AS BIGINT) > 0 AND CAST(setting AS BIGINT) < CAST(? AS BIGINT) THEN setting
		ELSE CAST(? AS TEXT)
	END FROM pg_settings WHERE name = 'lock_timeout'), true) IS NOT NULL
ON CONFLICT (name) DO UPDATE SET (owner_id, generation, acquired_at, expires_at, updated_at) = (
	SELECT EXCLUDED.owner_id,
		CASE WHEN scheduler_leases.owner_id = EXCLUDED.owner_id THEN scheduler_leases.generation ELSE scheduler_leases.generation + 1 END,
		CASE WHEN scheduler_leases.owner_id = EXCLUDED.owner_id THEN scheduler_leases.acquired_at ELSE renewal_clock.now END,
		renewal_clock.now + CAST(? AS BIGINT) * INTERVAL '1 microsecond',
		renewal_clock.now
	FROM (SELECT clock_timestamp() AS now) AS renewal_clock)
WHERE (scheduler_leases.expires_at <= clock_timestamp() OR scheduler_leases.owner_id = EXCLUDED.owner_id)
	AND scheduler_leases.generation > 0
	AND (scheduler_leases.owner_id = EXCLUDED.owner_id OR scheduler_leases.generation < ?)
	AND scheduler_leases.owner_id = ?
RETURNING name, owner_id, generation, acquired_at, expires_at, updated_at, statement_timestamp()`

// postgresSchedulerLeaseRead reads the lease row and the database clock
// without locking: a plain read never waits for a row lock.
const postgresSchedulerLeaseRead = `SELECT owner_id, generation, expires_at, clock_timestamp() FROM scheduler_leases WHERE name = ?`

func postgresSchedulerLeaseUpsertQuery(slotAware bool) string {
	if slotAware {
		return postgresSchedulerLeaseUpsert
	}
	return strings.Replace(postgresSchedulerLeaseUpsert,
		"WHERE set_config('apexload.slot_aware', '1', true) = '1'",
		"WHERE set_config('apexload.slot_aware', '0', true) = '0'",
		1,
	)
}

// tryAcquireSchedulerLeaseTermPostgres acquires or renews on PostgreSQL. A
// replica that does not own an unexpired lease learns so from a plain read
// and returns without touching the row lock, so a slow follower's attempts
// never queue the leader's renewals and fenced writes behind it.
func (s *SQLiteStore) tryAcquireSchedulerLeaseTermPostgres(ctx context.Context, name string, ownerID string, ttl time.Duration) (bool, *SchedulerLease, error) {
	current, found, err := s.readPostgresSchedulerLease(ctx, name)
	if err != nil {
		return false, nil, err
	}
	if found && current.ownerID != ownerID && current.expiresAt.After(current.databaseNow) {
		return false, nil, nil
	}
	// The owner the row names now ("" for no row): the upsert takes the row
	// only while it still names it (postgresSchedulerLeaseUpsert).
	previousOwner := ""
	if found {
		previousOwner = current.ownerID
	}
	ttlMicros := int64((ttl + time.Microsecond - 1) / time.Microsecond)
	lockBudget := func() int64 {
		if deadline, ok := ctx.Deadline(); ok {
			return postgresTimeoutMilliseconds(postgresLeaseLockBudget(time.Until(deadline)))
		}
		return 0
	}
	var lease SchedulerLease
	var storedGeneration int64
	var statementReceivedAt time.Time
	query := postgresSchedulerLeaseUpsertQuery(slotAwareLeaseFromContext(ctx))
	upsert := func(lockTimeoutMillis int64) error {
		return s.db.leasePoolFor(name).QueryRowContext(ctx, query,
			name, ownerID, name, ttlMicros,
			lockTimeoutMillis, lockTimeoutMillis, strconv.FormatInt(lockTimeoutMillis, 10),
			ttlMicros, maxLeaseGeneration, previousOwner).
			Scan(&lease.Name, &lease.OwnerID, &storedGeneration, &lease.AcquiredAt, &lease.ExpiresAt, &lease.UpdatedAt, &statementReceivedAt)
	}
	// A takeover of an expired lease first waits only briefly for the row
	// lock: an expired fenced writer that keeps it (frozen or partitioned) is
	// then evicted, and the upsert keeps waiting for the rest of its budget,
	// whether or not anything was evicted (another holder may simply be about
	// to finish).
	takeover := found && current.ownerID != ownerID
	budget := lockBudget()
	probed := false
	firstLock := budget
	if takeover && s.db.dialect == storeDialectPostgres {
		probe := postgresTimeoutMilliseconds(postgresTakeoverLockProbe)
		if budget == 0 || budget > probe {
			firstLock, probed = probe, true
		}
	}
	err = upsert(firstLock)
	if probed && postgresLockNotAvailable(err) && ctx.Err() == nil {
		if _, evictErr := s.evictExpiredSchedulerLeaseHolder(ctx, name, ownerID); evictErr != nil {
			slog.Warn("could not look for an expired scheduler lease holder to evict", "lease", name, "err", evictErr)
		}
		if ctx.Err() == nil {
			err = upsert(lockBudget())
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		// The upsert changed nothing: explain it from a plain read.
		current, found, err := s.readPostgresSchedulerLease(ctx, name)
		if err != nil || !found {
			return false, nil, err
		}
		if current.ownerID != ownerID && !current.expiresAt.After(current.databaseNow) && current.generation >= maxLeaseGeneration {
			return false, nil, fmt.Errorf("scheduler lease %q generation exhausted at %d", name, current.generation)
		}
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	if storedGeneration <= 0 {
		return false, nil, fmt.Errorf("scheduler lease %q has invalid generation %d", name, storedGeneration)
	}
	lease.Generation = uint64(storedGeneration)
	lease.SlotAware = slotAwareLeaseFromContext(ctx)
	lease.PreviousOwnerID, lease.PreviousOwnerKnown = previousOwner, true
	// Both instants are the server's clock: the wait between the statement's
	// receipt and the row update, network time excluded.
	lease.LockWait = max(lease.UpdatedAt.Sub(statementReceivedAt), 0)
	return true, &lease, nil
}

// postgresLeaseLockBudget is the server-side lock_timeout for a lease call
// with remaining time left on its context. The server's timer starts only
// when the statement arrives, so it is set short of the client's deadline by
// a margin: when the one-way latency is below the margin the server gives up
// first and a call the client abandoned does not acquire the row afterwards.
// On a slower link it can still land after the client gave up; the caller
// then releases its token on timeout (executionLeadership.tick).
func postgresLeaseLockBudget(remaining time.Duration) time.Duration {
	margin := max(100*time.Millisecond, remaining/10)
	return max(remaining-margin, time.Millisecond)
}

// readPostgresSchedulerLease reads the lease row with the database clock and
// takes no lock. An invalid generation is an error, as on every lease path.
func (s *SQLiteStore) readPostgresSchedulerLease(ctx context.Context, name string) (schedulerLeaseFenceRow, bool, error) {
	var row schedulerLeaseFenceRow
	err := s.db.leasePoolFor(name).QueryRowContext(ctx, postgresSchedulerLeaseRead, name).Scan(&row.ownerID, &row.generation, &row.expiresAt, &row.databaseNow)
	if errors.Is(err, sql.ErrNoRows) {
		return row, false, nil
	}
	if err != nil {
		return row, false, err
	}
	if row.generation <= 0 {
		return row, false, fmt.Errorf("scheduler lease %q has invalid generation %d", name, row.generation)
	}
	return row, true, nil
}

// tryAcquireSchedulerLeaseTermSQLite is the SQLite acquisition. SQLite has one
// connection and no row locks, so the clock read first cannot go stale behind
// another session's lock.
func (s *SQLiteStore) tryAcquireSchedulerLeaseTermSQLite(ctx context.Context, name string, ownerID string, ttl time.Duration) (bool, *SchedulerLease, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, nil, err
	}
	defer tx.Rollback()
	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return false, nil, fmt.Errorf("read scheduler database clock: %w", err)
	}
	// The owner the row names before this acquisition, in the same
	// transaction: SQLite serializes it with the write below.
	previousOwner := ""
	if err := tx.QueryRowContext(ctx, `SELECT owner_id FROM scheduler_leases WHERE name = ?`, name).Scan(&previousOwner); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, nil, err
	}
	expiresAt := now.Add(ttl)
	initialGeneration := int64(1)
	if strings.HasPrefix(name, "controller-execution-slot-") {
		var clusterMaxGen int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(generation), 0) FROM scheduler_leases WHERE name = ? OR name LIKE 'controller-execution-slot-%'`, ExecutionLeaseName).Scan(&clusterMaxGen); err != nil {
			return false, nil, err
		}
		if clusterMaxGen >= 1 {
			initialGeneration = clusterMaxGen + 1
		}
	}
	ctxSlotAware := slotAwareLeaseFromContext(ctx)
	result, err := tx.ExecContext(ctx, `INSERT INTO scheduler_leases (name, owner_id, generation, acquired_at, expires_at, updated_at, slot_aware)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
		owner_id=excluded.owner_id,
		generation=CASE WHEN scheduler_leases.owner_id = excluded.owner_id THEN scheduler_leases.generation ELSE scheduler_leases.generation + 1 END,
		acquired_at=CASE WHEN scheduler_leases.owner_id = excluded.owner_id THEN scheduler_leases.acquired_at ELSE excluded.acquired_at END,
		expires_at=excluded.expires_at,
		updated_at=excluded.updated_at,
		slot_aware=?
		WHERE (scheduler_leases.expires_at <= ? OR scheduler_leases.owner_id = ?)
		AND scheduler_leases.generation > 0
		AND (scheduler_leases.owner_id = ? OR scheduler_leases.generation < ?)`,
		name, ownerID, initialGeneration, now, expiresAt, now, ctxSlotAware, ctxSlotAware, now, ownerID, ownerID, maxLeaseGeneration)
	if err != nil {
		return false, nil, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, nil, err
	}
	if affected == 0 {
		var (
			currentOwner      string
			currentGeneration int64
			currentExpiresAt  time.Time
		)
		queryErr := tx.QueryRowContext(ctx, `SELECT owner_id, generation, expires_at FROM scheduler_leases WHERE name = ?`, name).
			Scan(&currentOwner, &currentGeneration, &currentExpiresAt)
		if queryErr != nil && !errors.Is(queryErr, sql.ErrNoRows) {
			return false, nil, queryErr
		}
		if queryErr == nil && currentGeneration <= 0 {
			return false, nil, fmt.Errorf("scheduler lease %q has invalid generation %d", name, currentGeneration)
		}
		if queryErr == nil && currentOwner != ownerID && !currentExpiresAt.After(now) && currentGeneration >= maxLeaseGeneration {
			return false, nil, fmt.Errorf("scheduler lease %q generation exhausted at %d", name, currentGeneration)
		}
		return false, nil, nil
	}
	var lease SchedulerLease
	var storedGeneration int64
	var slotAware any
	if err := tx.QueryRowContext(ctx, `SELECT name, owner_id, generation, acquired_at, expires_at, updated_at, COALESCE(slot_aware, 0) FROM scheduler_leases WHERE name = ? AND owner_id = ?`, name, ownerID).
		Scan(&lease.Name, &lease.OwnerID, &storedGeneration, &lease.AcquiredAt, &lease.ExpiresAt, &lease.UpdatedAt, &slotAware); err != nil {
		return false, nil, err
	}
	if storedGeneration <= 0 {
		return false, nil, fmt.Errorf("scheduler lease %q has invalid generation %d", name, storedGeneration)
	}
	lease.Generation = uint64(storedGeneration)
	lease.SlotAware = sqlBool(slotAware)
	lease.PreviousOwnerID, lease.PreviousOwnerKnown = previousOwner, true
	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	return true, &lease, nil
}

// ReleaseSchedulerLease relinquishes only a lease still owned by ownerID. The
// ownership predicate prevents a delayed shutdown from expiring a successor's
// lease after failover.
func (s *SQLiteStore) ReleaseSchedulerLease(name string, ownerID string) error {
	return s.ReleaseSchedulerLeaseContext(context.Background(), name, ownerID)
}

// ReleaseSchedulerLeaseContext is ReleaseSchedulerLease bounded by ctx, for a
// caller that must not wait without limit for the lease row or a connection.
func (s *SQLiteStore) ReleaseSchedulerLeaseContext(ctx context.Context, name string, ownerID string) error {
	name = strings.TrimSpace(name)
	ownerID = strings.TrimSpace(ownerID)
	if name == "" || ownerID == "" {
		return errors.New("scheduler lease name and owner_id are required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// Keep the row (and therefore its monotonic generation) while making it
	// immediately eligible for takeover. A delayed release remains fenced by the
	// exact owner predicate and cannot expire a successor's lease.
	query := `UPDATE scheduler_leases SET expires_at = updated_at WHERE name = ? AND owner_id = ?`
	if s.db.dialect == storeDialectPostgres {
		slotAware := "0"
		if slotAwareLeaseFromContext(ctx) {
			slotAware = "1"
		}
		query += fmt.Sprintf(` AND set_config('apexload.slot_aware', '%s', true) = '%s'`, slotAware, slotAware)
	}
	_, err := s.db.leasePoolFor(name).ExecContext(ctx, query, name, ownerID)
	return err
}

// SchedulerLeaseOwnerContext reports which owner token the lease row names
// (found is false when there is no row), expired or not. It is a plain read on
// the lease's own pool, bounded by ctx, and takes no lock.
func (s *SQLiteStore) SchedulerLeaseOwnerContext(ctx context.Context, name string) (string, bool, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", false, errors.New("scheduler lease name is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var ownerID string
	err := s.db.leasePoolFor(name).QueryRowContext(ctx, `SELECT owner_id FROM scheduler_leases WHERE name = ?`, name).Scan(&ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return ownerID, true, nil
}

func (s *SQLiteStore) GetSchedulerLease(name string) (*SchedulerLease, error) {
	var lease SchedulerLease
	var slotAware any
	err := s.db.QueryRow(`SELECT name, owner_id, generation, acquired_at, expires_at, updated_at, COALESCE(slot_aware, 0) FROM scheduler_leases WHERE name = ?`, name).
		Scan(&lease.Name, &lease.OwnerID, &lease.Generation, &lease.AcquiredAt, &lease.ExpiresAt, &lease.UpdatedAt, &slotAware)
	if err != nil {
		return nil, err
	}
	lease.SlotAware = sqlBool(slotAware)
	return &lease, nil
}

// MaxExecutionLeaseGenerationContext returns the highest persisted execution
// lease generation across Primary and all worker slots.
func (s *SQLiteStore) MaxExecutionLeaseGenerationContext(ctx context.Context) (uint64, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("storage is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var maxGen int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(generation), 0) FROM scheduler_leases WHERE name = ? OR name LIKE 'controller-execution-slot-%'`, ExecutionLeaseName).Scan(&maxGen); err != nil {
		return 0, err
	}
	if maxGen <= 0 {
		return 0, nil
	}
	return uint64(maxGen), nil
}

func scanScenarioSchedule(row scanner) (*ScenarioSchedule, error) {
	var schedule ScenarioSchedule
	var enabled any
	var governanceJSON string
	var blackoutWindowsJSON string
	var maintenanceWindowsJSON string
	var availabilityWindowsJSON string
	var analysisPolicySelectionsJSON string
	err := row.Scan(
		&schedule.ID,
		&schedule.ScenarioID,
		&schedule.ProjectID,
		&schedule.Revision,
		&schedule.Name,
		&schedule.CronExpr,
		&schedule.Timezone,
		&schedule.ReleaseID,
		&schedule.TimeslotID,
		&schedule.RunNameTemplate,
		&enabled,
		&schedule.ApprovalPolicy,
		&schedule.MissedRunPolicy,
		&schedule.ConflictSummary,
		&schedule.NextRequiredAction,
		&schedule.PendingApprovalID,
		&schedule.OwnerSubject,
		&schedule.OwnerDisplayName,
		&governanceJSON,
		&blackoutWindowsJSON,
		&maintenanceWindowsJSON,
		&availabilityWindowsJSON,
		&analysisPolicySelectionsJSON,
		&schedule.LastRunTestID,
		&schedule.LastRunAt,
		&schedule.NextRunAt,
		&schedule.DisabledFrom,
		&schedule.DisabledUntil,
		&schedule.LastError,
		&schedule.CreatedAt,
		&schedule.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	schedule.Enabled = sqlBool(enabled)
	schedule.ProjectID = normalizeProjectID(schedule.ProjectID)
	if schedule.Revision < 1 {
		schedule.Revision = 1
	}
	if governanceJSON != "" && governanceJSON != "null" {
		var governance ScenarioScheduleGovernance
		if err := json.Unmarshal([]byte(governanceJSON), &governance); err != nil {
			return nil, fmt.Errorf("decode scenario schedule %s governance_json: %w", schedule.ID, err)
		}
		schedule.Governance = &governance
	}
	if blackoutWindowsJSON != "" && blackoutWindowsJSON != "null" {
		if err := json.Unmarshal([]byte(blackoutWindowsJSON), &schedule.BlackoutWindows); err != nil {
			return nil, fmt.Errorf("decode scenario schedule %s blackout_windows_json: %w", schedule.ID, err)
		}
	}
	if maintenanceWindowsJSON != "" && maintenanceWindowsJSON != "null" {
		if err := json.Unmarshal([]byte(maintenanceWindowsJSON), &schedule.MaintenanceWindows); err != nil {
			return nil, fmt.Errorf("decode scenario schedule %s maintenance_windows_json: %w", schedule.ID, err)
		}
	}
	if availabilityWindowsJSON != "" && availabilityWindowsJSON != "null" {
		if err := json.Unmarshal([]byte(availabilityWindowsJSON), &schedule.AvailabilityWindows); err != nil {
			return nil, fmt.Errorf("decode scenario schedule %s availability_windows_json: %w", schedule.ID, err)
		}
	}
	if analysisPolicySelectionsJSON != "" && analysisPolicySelectionsJSON != "null" {
		if err := json.Unmarshal([]byte(analysisPolicySelectionsJSON), &schedule.AnalysisPolicySelections); err != nil {
			return nil, fmt.Errorf("decode scenario schedule %s analysis_policy_selections_json: %w", schedule.ID, err)
		}
	}
	return &schedule, nil
}

func collectScenarioSchedules(rows *sql.Rows) ([]*ScenarioSchedule, error) {
	var schedules []*ScenarioSchedule
	for rows.Next() {
		schedule, err := scanScenarioSchedule(rows)
		if err != nil {
			return nil, err
		}
		schedules = append(schedules, schedule)
	}
	return schedules, rows.Err()
}

func scanScenarioScheduleOccurrence(row scanner) (*ScenarioScheduleOccurrence, error) {
	var occurrence ScenarioScheduleOccurrence
	err := row.Scan(
		&occurrence.ID,
		&occurrence.ScheduleID,
		&occurrence.ScenarioID,
		&occurrence.ProjectID,
		&occurrence.ScheduleRevision,
		&occurrence.Revision,
		&occurrence.TransitionToken,
		&occurrence.PlannedAt,
		&occurrence.MaterializedAt,
		&occurrence.Status,
		&occurrence.ReasonCode,
		&occurrence.TestID,
		&occurrence.ApprovalID,
		&occurrence.ConflictSummary,
		&occurrence.CreatedAt,
		&occurrence.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	occurrence.ProjectID = normalizeProjectID(occurrence.ProjectID)
	if occurrence.ScheduleRevision < 1 {
		occurrence.ScheduleRevision = 1
	}
	if occurrence.Revision < 1 {
		occurrence.Revision = 1
	}
	return &occurrence, nil
}

func collectScenarioScheduleOccurrences(rows *sql.Rows) ([]*ScenarioScheduleOccurrence, error) {
	var occurrences []*ScenarioScheduleOccurrence
	for rows.Next() {
		occurrence, err := scanScenarioScheduleOccurrence(rows)
		if err != nil {
			return nil, err
		}
		occurrences = append(occurrences, occurrence)
	}
	return occurrences, rows.Err()
}

func scanScenarioScheduleApproval(row scanner) (*ScenarioScheduleApproval, error) {
	var approval ScenarioScheduleApproval
	err := row.Scan(
		&approval.ID,
		&approval.ScheduleID,
		&approval.ScenarioID,
		&approval.ProjectID,
		&approval.ScheduleRevision,
		&approval.Policy,
		&approval.Status,
		&approval.RequestedBy,
		&approval.RequestedAt,
		&approval.ResolvedBy,
		&approval.ResolvedAt,
		&approval.DecisionReason,
		&approval.RequiredRole,
		&approval.CreatedAt,
		&approval.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	approval.ProjectID = normalizeProjectID(approval.ProjectID)
	if approval.ScheduleRevision < 1 {
		approval.ScheduleRevision = 1
	}
	return &approval, nil
}

func collectScenarioScheduleApprovals(rows *sql.Rows) ([]*ScenarioScheduleApproval, error) {
	var approvals []*ScenarioScheduleApproval
	for rows.Next() {
		approval, err := scanScenarioScheduleApproval(rows)
		if err != nil {
			return nil, err
		}
		approvals = append(approvals, approval)
	}
	return approvals, rows.Err()
}
