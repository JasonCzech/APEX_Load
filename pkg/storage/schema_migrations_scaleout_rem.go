package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jasonczech/apexload/pkg/runcontract"
)

const (
	scaleoutBackfilledQuotaResizeMigrationName = "scaleout-backfilled-quota-resize"
	scaleoutSlotGuardResetMigrationName        = "scaleout-slot-guard-reset"
)

// The SQL migration 117's data step runs. dataStepWithSQL folds it into the
// step's name, so the migration's fingerprint covers it: the status list is
// rendered from the registry (as migrations 108 and 109 do), and a change to
// runcontract.LoadGeneratingRunStatuses that would change what this shipped
// migration selects fails its pinned fingerprint.
var quotaResizeSelectV117SQL = `SELECT r.test_id, r.reserved_vusers, r.created_at, COALESCE(t.total_vusers, 0),
		COALESCE(t.groups_json, ''), COALESCE(t.goal_config_json, ''), COALESCE(t.traffic_profile_json, ''),
		COALESCE(t.assignment_json, '')
		FROM test_quota_reservations r
		JOIN tests t ON t.id = r.test_id
		WHERE r.state = 'active' AND r.grant_id = '' AND r.updated_at = r.created_at
		  AND t.placement_state = 'in_window'
		  AND t.status IN ` + sqlLiteralIn(runcontract.LoadGeneratingRunStatuses)

const (
	quotaResizeLedgerV117SQL     = `SELECT applied_at FROM schema_migrations WHERE version = 109`
	quotaResizeRaiseV117SQLite   = `UPDATE test_quota_reservations SET reserved_vusers = ?, updated_at = CURRENT_TIMESTAMP WHERE test_id = ? AND state = 'active' AND grant_id = '' AND reserved_vusers = ? AND updated_at = created_at`
	quotaResizeRaiseV117Postgres = `UPDATE test_quota_reservations SET reserved_vusers = $1, updated_at = CURRENT_TIMESTAMP WHERE test_id = $2 AND state = 'active' AND grant_id = '' AND reserved_vusers = $3 AND updated_at = created_at`
	quotaResizeTestV117SQLite    = `UPDATE tests SET reserved_vusers = ? WHERE id = ? AND COALESCE(reserved_vusers, 0) < ?`
	quotaResizeTestV117Postgres  = `UPDATE tests SET reserved_vusers = $1 WHERE id = $2 AND COALESCE(reserved_vusers, 0) < $3`
)

// scaleoutBackfilledQuotaResizeMigration (117) is data only. Migration 109
// sized the quota reservations it backfilled from traffic-profile fields the
// profile never serializes (phases/stages), so a profile-driven run was
// recorded at its static group size (SO-14); 117 raises those rows
// (resizeBackfilledQuotaReservationsV117). It locks only the reservation and
// run rows it raises, never a lease row: fenced writers lock slot 0's lease
// row before a run's row, so taking them the other way round in one
// transaction could deadlock (the slot guard reset is migration 118, a
// transaction of its own).
func scaleoutBackfilledQuotaResizeMigration() schemaMigration {
	return schemaMigration{
		version: 117,
		name:    scaleoutBackfilledQuotaResizeMigrationName,
		dataStep: dataStepWithSQL("raise 109-backfilled quota reservations to the runtime traffic profile",
			quotaResizeLedgerV117SQL, quotaResizeSelectV117SQL,
			quotaResizeRaiseV117SQLite, quotaResizeRaiseV117Postgres,
			quotaResizeTestV117SQLite, quotaResizeTestV117Postgres),
		data: resizeBackfilledQuotaReservationsV117,
	}
}

// resizeBackfilledQuotaReservationsV117 raises each reservation migration 109
// backfilled too small to the figure the runtime formula gives, reading the
// profile as it is serialized (runtime_target and mappings). A row qualifies
// only while it is still exactly as 109 wrote it: created no later than 109
// was applied, never updated since (updated_at = created_at; every other
// writer sets updated_at), and holding 109's own figure for its run (109's
// frozen computeMigrationQuotaCeilingAndPool). A row the runtime wrote is
// left alone even when its figure is below this formula's: the runtime counts
// static groups no mapping covers only while they run together, where the
// formula here sums them. Of 109's figures only a vusers profile with mappings
// can fall short of this formula, so those are the rows raised. The raise is
// a compare-and-set on the row as read and bumps updated_at, so it is
// idempotent and never undoes a change made since; granted (worker)
// reservations and finished runs are left alone.
//
// created_at is the database's clock and applied_at the controller's that
// applied 109. If the database's clock ran ahead, some of 109's rows look
// later than 109 and are not raised (the state before this fix); a runtime
// row written within a clock skew behind applied_at could still pass, as
// long as it also holds 109's figure unchanged.
func resizeBackfilledQuotaReservationsV117(ctx context.Context, tx schemaMigrationTx) error {
	var appliedAt sql.NullTime
	if err := tx.QueryRowContext(ctx, quotaResizeLedgerV117SQL).Scan(&appliedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("read when migration 109 was applied: %w", err)
	}
	if !appliedAt.Valid {
		return nil
	}
	rows, err := tx.QueryContext(ctx, quotaResizeSelectV117SQL)
	if err != nil {
		return fmt.Errorf("select in-window quota reservations: %w", err)
	}
	type resize struct {
		testID     string
		backfilled int
		reserved   int
	}
	var pending []resize
	for rows.Next() {
		var (
			testID                                        string
			reserved, totalVUsers                         int
			createdAt                                     sql.NullTime
			groupsJSON, goalJSON, trafficJSON, assignJSON string
		)
		if err := rows.Scan(&testID, &reserved, &createdAt, &totalVUsers, &groupsJSON, &goalJSON, &trafficJSON, &assignJSON); err != nil {
			_ = rows.Close()
			return err
		}
		if !createdAt.Valid || createdAt.Time.After(appliedAt.Time) {
			continue
		}
		if backfilled, _ := computeMigrationQuotaCeilingAndPool(totalVUsers, groupsJSON, goalJSON, trafficJSON, assignJSON); reserved != backfilled {
			continue
		}
		if want := quotaCeilingV117(totalVUsers, groupsJSON, goalJSON, trafficJSON, assignJSON); want > reserved {
			pending = append(pending, resize{testID: testID, backfilled: reserved, reserved: want})
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	reservationStmt, testStmt := quotaResizeRaiseV117SQLite, quotaResizeTestV117SQLite
	if tx.Dialect() == storeDialectPostgres {
		reservationStmt, testStmt = quotaResizeRaiseV117Postgres, quotaResizeTestV117Postgres
	}
	for _, item := range pending {
		result, err := tx.ExecContext(ctx, reservationStmt, item.reserved, item.testID, item.backfilled)
		if err != nil {
			return fmt.Errorf("raise test_quota_reservations for %s: %w", item.testID, err)
		}
		raised, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("raise test_quota_reservations for %s: %w", item.testID, err)
		}
		if raised == 0 {
			// Changed since it was read: no longer as 109 wrote it.
			continue
		}
		if _, err := tx.ExecContext(ctx, testStmt, item.reserved, item.testID, item.reserved); err != nil {
			return fmt.Errorf("raise tests.reserved_vusers for %s: %w", item.testID, err)
		}
	}
	return nil
}

// quotaCeilingV117 is migration 117's frozen copy of the runtime quota
// ceiling formula (computeRuntimeQuotaCeilingAndPool as of this migration):
// the run's peak VUsers from its static groups and stages, goal max_vusers
// plus observers, and the runtime traffic profile, plus the recovery spare.
// It is frozen so later changes to the live formula never change what this
// migration does.
func quotaCeilingV117(totalVUsers int, groupsJSON, goalJSON, trafficJSON, assignmentJSON string) int {
	var assign struct {
		RecoverySpareVUsers int `json:"recovery_spare_vusers"`
	}
	if strings.TrimSpace(assignmentJSON) != "" && strings.TrimSpace(assignmentJSON) != "null" {
		_ = json.Unmarshal([]byte(assignmentJSON), &assign)
	}
	type stageSpec struct {
		TargetVUsers int `json:"target_vusers"`
	}
	type groupSpec struct {
		Name   string      `json:"name"`
		VUsers int         `json:"vusers"`
		Role   string      `json:"role"`
		Stages []stageSpec `json:"stages"`
	}
	var groups []groupSpec
	if strings.TrimSpace(groupsJSON) != "" && strings.TrimSpace(groupsJSON) != "null" {
		_ = json.Unmarshal([]byte(groupsJSON), &groups)
	}
	var goal struct {
		MaxVUsers *int `json:"max_vusers"`
	}
	hasGoalMaxVUsers := false
	goalMaxVUsers := 0
	if strings.TrimSpace(goalJSON) != "" && strings.TrimSpace(goalJSON) != "null" {
		if err := json.Unmarshal([]byte(goalJSON), &goal); err == nil && goal.MaxVUsers != nil && *goal.MaxVUsers > 0 {
			hasGoalMaxVUsers = true
			goalMaxVUsers = *goal.MaxVUsers
		}
	}
	groupBasePeak := 0
	observerPeak := 0
	groupPeaks := make([]int, len(groups))
	for i, g := range groups {
		isObserver := strings.EqualFold(strings.TrimSpace(g.Role), "observer")
		gPeak := max(0, g.VUsers)
		if !hasGoalMaxVUsers || isObserver {
			for _, st := range g.Stages {
				gPeak = max(gPeak, max(0, st.TargetVUsers))
			}
		}
		groupPeaks[i] = gPeak
		groupBasePeak += gPeak
		if isObserver {
			observerPeak += gPeak
		}
	}
	goalPeak := 0
	if hasGoalMaxVUsers {
		goalPeak = goalMaxVUsers + observerPeak
	}
	trafficPeak := 0
	hasVUserTrafficProfileMappings := false
	if strings.TrimSpace(trafficJSON) != "" && strings.TrimSpace(trafficJSON) != "null" {
		var traffic struct {
			RuntimeTarget string `json:"runtime_target"`
			Mappings      []struct {
				GroupName  string  `json:"group_name"`
				PeakTarget float64 `json:"peak_target"`
				Points     []struct {
					Target float64 `json:"target"`
				} `json:"points"`
			} `json:"mappings"`
			Phases []stageSpec `json:"phases"`
			Stages []stageSpec `json:"stages"`
		}
		if err := json.Unmarshal([]byte(trafficJSON), &traffic); err == nil {
			runtimeTarget := strings.ToLower(strings.TrimSpace(traffic.RuntimeTarget))
			if runtimeTarget == "vusers" {
				hasVUserTrafficProfileMappings = len(traffic.Mappings) > 0
				managed := make(map[string]struct{}, len(traffic.Mappings))
				profilePeak := 0
				for _, m := range traffic.Mappings {
					if key := strings.Join(strings.Fields(strings.ToLower(m.GroupName)), " "); key != "" {
						managed[key] = struct{}{}
					}
					mp := m.PeakTarget
					for _, pt := range m.Points {
						if pt.Target > mp {
							mp = pt.Target
						}
					}
					if mp > 0 {
						profilePeak += int(mp)
					}
				}
				staticUnmapped := 0
				for i, g := range groups {
					key := strings.Join(strings.Fields(strings.ToLower(g.Name)), " ")
					if _, isManaged := managed[key]; !isManaged {
						staticUnmapped += groupPeaks[i]
					}
				}
				trafficPeak = profilePeak + staticUnmapped
			} else if runtimeTarget == "tps" {
				trafficPeak = max(groupBasePeak, goalPeak)
			}
			for _, p := range slices.Concat(traffic.Phases, traffic.Stages) {
				trafficPeak = max(trafficPeak, max(0, p.TargetVUsers))
			}
		}
	}
	peak := max(max(0, totalVUsers), max(max(groupBasePeak, goalPeak), trafficPeak))
	if hasVUserTrafficProfileMappings && trafficPeak > 0 {
		peak = max(trafficPeak, goalPeak)
	}
	return peak + max(0, assign.RecoverySpareVUsers)
}

// postgresSlotGuardResetV118SQL is migration 118's PostgreSQL slot-guard
// reset (SO-62). To clear worker_lease_until under its new trigger, migration
// 115 updated the slot-0 lease row in a slot-aware session, which marked the
// row slot-aware whoever held it, and copied that into
// controller_slot_guard_state. On a direct upgrade with an older,
// non-slot-aware leader still running, a new pod could then take a worker
// slot until that leader's next renewal failed; a worker write still running
// a pre-115 trigger body (which checks the slot-0 row, not the guard) could
// get through the same way.
//
// When a live worker lease exists the primary is provably slot-aware (a
// non-slot-aware slot-0 write refuses while workers are live), so nothing
// changes. Otherwise both the guard and the slot-0 row go back to not
// slot-aware, and the next slot-aware renewal of slot 0 sets both again (the
// trigger's AFTER branch for a slot-aware slot-0 write); worker acquisitions
// wait for it.
//
// The table lock comes first, before the transaction locks anything else,
// and in EXCLUSIVE mode: it waits for every lease write and every fenced
// writer holding a lease row (FOR UPDATE) to finish and keeps new ones out,
// so the row updates after it wait on nobody. A weaker mode (SHARE ROW
// EXCLUSIVE) is granted while a fenced writer holds slot 0's row; the reset's
// update of that row would then wait on the writer while the writer's own
// lease update waited on the table lock, a deadlock. The worker check reads
// only after the lock, in a statement of its own, and the runner's
// transaction is READ COMMITTED (beginBaselineBuild), so it sees every worker
// lease committed before the lock. The slot guard triggers are off for the
// one row update: left on, they would overwrite the flag from the session
// and, for a non-slot-aware write, refuse while worker-owned work (scale
// state, worker quota rows) remains. Turning them off and on inside this
// transaction is never visible to another session.
const postgresSlotGuardResetV118SQL = `DO $body$
BEGIN
	LOCK TABLE scheduler_leases IN EXCLUSIVE MODE;
	IF EXISTS (
		SELECT 1 FROM scheduler_leases
		WHERE name LIKE 'controller-execution-slot-%' AND expires_at > clock_timestamp()
	) THEN
		RETURN;
	END IF;
	UPDATE controller_slot_guard_state SET slot_aware = FALSE WHERE id = 1 AND slot_aware = TRUE;
	IF EXISTS (SELECT 1 FROM scheduler_leases WHERE name = 'controller-execution-leader' AND slot_aware = TRUE) THEN
		ALTER TABLE scheduler_leases DISABLE TRIGGER apexload_scheduler_leases_slot_guard;
		ALTER TABLE scheduler_leases DISABLE TRIGGER apexload_scheduler_leases_slot_after_guard;
		UPDATE scheduler_leases SET slot_aware = FALSE WHERE name = 'controller-execution-leader';
		ALTER TABLE scheduler_leases ENABLE TRIGGER apexload_scheduler_leases_slot_guard;
		ALTER TABLE scheduler_leases ENABLE TRIGGER apexload_scheduler_leases_slot_after_guard;
	END IF;
END
$body$`

// scaleoutSlotGuardResetMigration (118) resets the PostgreSQL slot guard that
// migration 115 armed whoever held slot 0 (postgresSlotGuardResetV118SQL).
// SQLite has no worker slots, so there it does nothing.
func scaleoutSlotGuardResetMigration() schemaMigration {
	return schemaMigration{
		version:  118,
		name:     scaleoutSlotGuardResetMigrationName,
		postgres: []string{postgresSlotGuardResetV118SQL},
	}
}
