package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ScaleOutDisableBlockers summarizes active or bound worker-slot state that
// forbids restarting a shared PostgreSQL deployment with scale-out disabled.
type ScaleOutDisableBlockers struct {
	LiveWorkerLeases            bool
	LiveWorkerInstances         bool
	ActiveOrBoundTests          bool
	PendingWorkerArchive        bool
	ActiveWorkerSessions        bool
	WorkerPoolsOrTargets        bool
	ActiveWorkerCapacityIntents bool
	ControllerScaleStateActive  bool
	WorkerQuotaReservations     bool
	OpenWorkerLiveTables        bool
}

// Any reports whether any worker-slot state remains present.
func (b ScaleOutDisableBlockers) Any() bool {
	return b.LiveWorkerLeases ||
		b.LiveWorkerInstances ||
		b.ActiveOrBoundTests ||
		b.PendingWorkerArchive ||
		b.ActiveWorkerSessions ||
		b.WorkerPoolsOrTargets ||
		b.ActiveWorkerCapacityIntents ||
		b.ControllerScaleStateActive ||
		b.WorkerQuotaReservations ||
		b.OpenWorkerLiveTables
}

// Summary returns a human-readable list of active blocker categories.
func (b ScaleOutDisableBlockers) Summary() string {
	var parts []string
	if b.LiveWorkerLeases {
		parts = append(parts, "live worker slot leases")
	}
	if b.LiveWorkerInstances {
		parts = append(parts, "live worker controller instances")
	}
	if b.ActiveOrBoundTests {
		parts = append(parts, "active or bound worker-slot tests")
	}
	if b.PendingWorkerArchive {
		parts = append(parts, "pending worker-slot archive work")
	}
	if b.ActiveWorkerSessions {
		parts = append(parts, "active worker-slot interactive sessions")
	}
	if b.WorkerPoolsOrTargets {
		parts = append(parts, "worker-slot fleet pools or execution targets")
	}
	if b.ActiveWorkerCapacityIntents {
		parts = append(parts, "worker-slot provisioning requests or capacity intents")
	}
	if b.ControllerScaleStateActive {
		parts = append(parts, "active multi-controller autoscaling or drain state")
	}
	if b.WorkerQuotaReservations {
		parts = append(parts, "worker-slot quota reservations")
	}
	if b.OpenWorkerLiveTables {
		parts = append(parts, "open worker-slot live tables")
	}
	return strings.Join(parts, ", ")
}

// CheckScaleOutDisableBlockersContext inspects the shared database using the
// database clock to verify that no worker-slot state remains before running
// with APEXLOAD_CONTROLLER_SCALE_OUT disabled.
func (s *SQLiteStore) CheckScaleOutDisableBlockersContext(ctx context.Context) (ScaleOutDisableBlockers, error) {
	if s == nil || s.db == nil {
		return ScaleOutDisableBlockers{}, errors.New("storage is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ScaleOutDisableBlockers{}, err
	}
	defer tx.Rollback()

	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return ScaleOutDisableBlockers{}, fmt.Errorf("read database clock: %w", err)
	}

	var blockers ScaleOutDisableBlockers
	// worker_lease_until is no longer written (migration 115 moved the
	// worker/primary coupling to controller_slot_guard_state and cleared it),
	// so only live worker lease rows block.
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM scheduler_leases
			WHERE name LIKE 'controller-execution-slot-%' AND expires_at > ?
		)`, now).Scan(&blockers.LiveWorkerLeases); err != nil {
		return ScaleOutDisableBlockers{}, fmt.Errorf("check worker slot leases: %w", err)
	}

	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM controller_instances
			WHERE execution_slot >= 1 AND expires_at > ?
		)`, now).Scan(&blockers.LiveWorkerInstances); err != nil {
		return ScaleOutDisableBlockers{}, fmt.Errorf("check worker controller instances: %w", err)
	}

	hasPlacementState, err := s.tableHasColumnTx(ctx, tx, "tests", "placement_state")
	if err != nil {
		return ScaleOutDisableBlockers{}, fmt.Errorf("inspect tests schema: %w", err)
	}
	if hasPlacementState {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
				SELECT 1 FROM tests
				WHERE (execution_slot >= 1 OR grant_slot > 0)
				  AND placement_state <> 'completed'
				  AND (status IS NULL OR status NOT IN `+terminalRunStatusIn+` OR placement_state = 'in_window')
			)`, terminalRunStatusArgs...).Scan(&blockers.ActiveOrBoundTests); err != nil {
			return ScaleOutDisableBlockers{}, fmt.Errorf("check worker-slot tests: %w", err)
		}
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
				SELECT 1 FROM archive_finalization_jobs j
				JOIN tests t ON t.id = j.test_id
				WHERE t.execution_slot >= 1 AND COALESCE(j.refresh_token, '') = ''
			) OR EXISTS (SELECT 1`+currentArchiveCollection+` AND t.execution_slot >= 1 AND c.resolved = 0 AND c.exhausted = 0)`).Scan(&blockers.PendingWorkerArchive); err != nil {
			return ScaleOutDisableBlockers{}, fmt.Errorf("check worker-slot archive work: %w", err)
		}
	} else {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
				SELECT 1 FROM tests
				WHERE execution_slot >= 1
				  AND (status IS NULL OR status NOT IN `+terminalRunStatusIn+`)
			)`, terminalRunStatusArgs...).Scan(&blockers.ActiveOrBoundTests); err != nil {
			return ScaleOutDisableBlockers{}, fmt.Errorf("check worker-slot tests: %w", err)
		}
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
				SELECT 1 FROM archive_finalization_jobs j
				JOIN tests t ON t.id = j.test_id
				WHERE t.execution_slot >= 1
			) OR EXISTS (
				SELECT 1 FROM archive_refresh_jobs r
				JOIN tests t ON t.id = r.test_id
				WHERE t.execution_slot >= 1
			) OR EXISTS (SELECT 1`+currentArchiveCollection+` AND t.execution_slot >= 1 AND c.resolved = 0 AND c.exhausted = 0)`).Scan(&blockers.PendingWorkerArchive); err != nil {
			return ScaleOutDisableBlockers{}, fmt.Errorf("check worker-slot archive work: %w", err)
		}
	}

	hasSessionSlotCol, err := s.tableHasColumnTx(ctx, tx, "replay_session_leases", "execution_slot")
	if err != nil {
		return ScaleOutDisableBlockers{}, fmt.Errorf("inspect replay_session_leases schema: %w", err)
	}
	if hasSessionSlotCol {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
				SELECT 1 FROM replay_session_leases
				WHERE execution_slot >= 1 AND state = ? AND expires_at > ?
			)`, replaySessionStateActive, now).Scan(&blockers.ActiveWorkerSessions); err != nil {
			return ScaleOutDisableBlockers{}, fmt.Errorf("check worker-slot sessions: %w", err)
		}
	}

	hasPoolSlotCol, err := s.tableHasColumnTx(ctx, tx, "fleet_pools", "execution_slot")
	if err != nil {
		return ScaleOutDisableBlockers{}, fmt.Errorf("inspect fleet_pools schema: %w", err)
	}
	if hasPoolSlotCol {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
				SELECT 1 FROM fleet_pools WHERE execution_slot > 0
			) OR EXISTS (
				SELECT 1 FROM execution_targets WHERE execution_slot > 0
			)`).Scan(&blockers.WorkerPoolsOrTargets); err != nil {
			return ScaleOutDisableBlockers{}, fmt.Errorf("check worker-slot pools and targets: %w", err)
		}
	}

	hasIntentSlotCol, err := s.tableHasColumnTx(ctx, tx, "provisioning_requests", "execution_slot")
	if err != nil {
		return ScaleOutDisableBlockers{}, fmt.Errorf("inspect provisioning_requests schema: %w", err)
	}
	if hasIntentSlotCol {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
				SELECT 1 FROM provisioning_requests WHERE execution_slot > 0 AND LOWER(TRIM(COALESCE(status, ''))) NOT IN `+sqlLiteralIn(provisioningRequestFinishedStatuses)+`
			) OR EXISTS (
				SELECT 1 FROM capacity_instance_intents WHERE execution_slot > 0 AND state <> ?
			)`, CapacityIntentTerminated).Scan(&blockers.ActiveWorkerCapacityIntents); err != nil {
			return ScaleOutDisableBlockers{}, fmt.Errorf("check worker-slot capacity intents: %w", err)
		}
	}

	hasScaleState, err := s.tableHasColumnTx(ctx, tx, "controller_scale_state", "desired_slots")
	if err != nil {
		return ScaleOutDisableBlockers{}, fmt.Errorf("inspect controller_scale_state schema: %w", err)
	}
	if hasScaleState {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM controller_scale_state
			WHERE desired_slots > 1
			   OR held_desired_replicas > 0
			   OR draining_slots_json <> '[]'
			   OR manual_drain_slots_json <> '[]'
			   OR retired_slots_json <> '[]'
			   OR retiring_instance_id <> ''
		)`).Scan(&blockers.ControllerScaleStateActive); err != nil {
			return ScaleOutDisableBlockers{}, fmt.Errorf("check controller scale state: %w", err)
		}
	}

	hasQuotaSlotCol, err := s.tableHasColumnTx(ctx, tx, "test_quota_reservations", "execution_slot")
	if err != nil {
		return ScaleOutDisableBlockers{}, fmt.Errorf("inspect test_quota_reservations schema: %w", err)
	}
	if hasQuotaSlotCol {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM test_quota_reservations
			WHERE execution_slot >= 1
		)`).Scan(&blockers.WorkerQuotaReservations); err != nil {
			return ScaleOutDisableBlockers{}, fmt.Errorf("check worker-slot quota reservations: %w", err)
		}
	}

	hasLiveTableOwnerCol, err := s.tableHasColumnTx(ctx, tx, "live_tables", "owner_lease_name")
	if err != nil {
		return ScaleOutDisableBlockers{}, fmt.Errorf("inspect live_tables schema: %w", err)
	}
	if hasLiveTableOwnerCol {
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM live_tables
			WHERE owner_lease_name LIKE 'controller-execution-slot-%'
			  AND state <> 'closed'
		)`).Scan(&blockers.OpenWorkerLiveTables); err != nil {
			return ScaleOutDisableBlockers{}, fmt.Errorf("check worker-slot live tables: %w", err)
		}
	}

	return blockers, nil
}

// ResetUnboundIntendedSlotsContext clears purely advisory intended_slot values
// on 'unbound' tests when shutting down or disabling scale-out.
func (s *SQLiteStore) ResetUnboundIntendedSlotsContext(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("storage is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	hasPlacementState, err := s.tableHasColumnTx(ctx, tx, "tests", "placement_state")
	if err != nil {
		return err
	}
	if !hasPlacementState {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tests SET intended_slot = 0 WHERE placement_state = 'unbound' AND intended_slot <> 0`); err != nil {
		return fmt.Errorf("reset unbound intended_slot: %w", err)
	}
	return tx.Commit()
}

func (s *SQLiteStore) replaySessionLeasesHasExecutionSlotTx(ctx context.Context, tx *storeTx) (bool, error) {
	return s.tableHasColumnTx(ctx, tx, "replay_session_leases", "execution_slot")
}

func (s *SQLiteStore) tableHasColumnTx(ctx context.Context, tx *storeTx, table, column string) (bool, error) {
	if s.db.dialect == storeDialectPostgres {
		var exists bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = ?
			  AND column_name = ?
		)`, table, column).Scan(&exists)
		return exists, err
	}
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dflt any
		var pk int
		if scanErr := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); scanErr != nil {
			return false, scanErr
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}
