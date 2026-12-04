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
	LiveWorkerLeases     bool
	LiveWorkerInstances  bool
	ActiveOrBoundTests   bool
	PendingWorkerArchive bool
	ActiveWorkerSessions bool
}

// Any reports whether any worker-slot state remains present.
func (b ScaleOutDisableBlockers) Any() bool {
	return b.LiveWorkerLeases ||
		b.LiveWorkerInstances ||
		b.ActiveOrBoundTests ||
		b.PendingWorkerArchive ||
		b.ActiveWorkerSessions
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
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM scheduler_leases
			WHERE (name LIKE 'controller-execution-slot-%' AND expires_at > ?)
			   OR (name = ? AND worker_lease_until IS NOT NULL AND worker_lease_until > ?)
		)`, now, ExecutionLeaseName, now).Scan(&blockers.LiveWorkerLeases); err != nil {
		return ScaleOutDisableBlockers{}, fmt.Errorf("check worker slot leases: %w", err)
	}

	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM controller_instances
			WHERE execution_slot >= 1 AND expires_at > ?
		)`, now).Scan(&blockers.LiveWorkerInstances); err != nil {
		return ScaleOutDisableBlockers{}, fmt.Errorf("check worker controller instances: %w", err)
	}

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

	hasSessionSlotCol, err := s.replaySessionLeasesHasExecutionSlotTx(ctx, tx)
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

	return blockers, nil
}

func (s *SQLiteStore) replaySessionLeasesHasExecutionSlotTx(ctx context.Context, tx *storeTx) (bool, error) {
	if s.db.dialect == storeDialectPostgres {
		var exists bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = 'replay_session_leases'
			  AND column_name = 'execution_slot'
		)`).Scan(&exists)
		return exists, err
	}
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info('replay_session_leases')`)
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
		if name == "execution_slot" {
			return true, nil
		}
	}
	return false, rows.Err()
}
