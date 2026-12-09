package storage

import (
	"context"
	"strings"
)

// ReleaseSchedulerLeaseTermIfTestsIdle expires an exact durable lease term only
// when no test can be executing and no primary archive work remains pending.
// The lease row is locked before reading tests, using the same lock order as
// fenced start commits. A concurrent start either
// commits first and blocks release, or loses its lease and cannot dispatch.
// Unknown statuses deliberately block this exceptional recovery operation.
//
// ctx bounds the whole transaction, connection setup included. Every error
// before the commit, and a commit refused at the writer's local lease deadline
// (rolled back without being sent), is wrapped in
// ErrLeaseTermChangeNotCommitted: the term is then intact. Only an error from
// the commit itself is ambiguous.
func (s *SQLiteStore) ReleaseSchedulerLeaseTermIfTestsIdle(ctx context.Context, name, owner string, generation uint64) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	name, owner = strings.TrimSpace(name), strings.TrimSpace(owner)
	slot, err := resolveFencedExecutionSlot(name)
	if err != nil {
		return false, leaseTermChangeNotCommitted(err)
	}
	tx, err := s.beginExecutionLeaseTermTransactionContext(ctx, name, owner, generation)
	if err != nil || tx == nil {
		return false, leaseTermChangeNotCommitted(err)
	}
	defer tx.Rollback()
	if slot >= 1 {
		if s.db.dialect == storeDialectPostgres {
			var slotAware any
			if err := tx.QueryRowContext(ctx, `SELECT slot_aware FROM scheduler_leases WHERE name = ? FOR UPDATE`, ExecutionLeaseName).Scan(&slotAware); err != nil {
				return false, leaseTermChangeNotCommitted(err)
			}
		}
		if _, err := refuseGrantedTestsForTermTx(ctx, tx, s.db.dialect, slot, owner, generation); err != nil {
			return false, leaseTermChangeNotCommitted(err)
		}
	}
	var busy bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM tests WHERE (execution_slot = ? AND (status IS NULL OR status NOT IN `+idleLeaseReleasableRunStatusIn+`)) OR (grant_slot = ? AND placement_state = 'granted'))`,
		joinArgs([]any{slot}, idleLeaseReleasableRunStatusArgs, []any{slot})...).Scan(&busy); err != nil {
		return false, leaseTermChangeNotCommitted(err)
	}
	if busy {
		return false, nil
	}
	// An idle test may still own unpublished files on this lease holder's private
	// staging volume. Do not move collection/publication to a different replica
	// until that work is resolved (or collection explicitly exhausts its budget).
	// Primary (slot 0) also guards orphan finalization jobs whose tests row is
	// gone and completed worker runs whose post-window refresh work lives on
	// slot 0; worker slots inspect only initial in-window work on their own slot.
	archiveQuery := `SELECT EXISTS (
			SELECT 1 FROM archive_finalization_jobs j
			JOIN tests t ON t.id = j.test_id
			WHERE t.execution_slot = ? AND COALESCE(j.refresh_token, '') = ''
		) OR EXISTS (SELECT 1` + currentArchiveCollection + ` AND t.execution_slot = ? AND c.resolved = 0 AND c.exhausted = 0)`
	archiveArgs := []any{slot, slot}
	if slot == 0 {
		archiveQuery = `SELECT EXISTS (
				SELECT 1 FROM archive_finalization_jobs j
				LEFT JOIN tests t ON t.id = j.test_id
				WHERE t.id IS NULL OR t.execution_slot = 0 OR t.placement_state = 'completed' OR COALESCE(j.refresh_token, '') <> ''
			) OR EXISTS (
				SELECT 1 FROM archive_refresh_jobs r
				LEFT JOIN tests t ON t.id = r.test_id
				WHERE t.id IS NULL OR t.execution_slot = 0 OR t.placement_state = 'completed'
			) OR EXISTS (SELECT 1` + currentArchiveCollection + ` AND (t.execution_slot = 0 OR t.placement_state = 'completed') AND c.resolved = 0 AND c.exhausted = 0)`
		archiveArgs = nil
	}
	if err := tx.QueryRowContext(ctx, archiveQuery, archiveArgs...).Scan(&busy); err != nil {
		return false, leaseTermChangeNotCommitted(err)
	}
	if busy {
		return false, nil
	}
	hasSessionSlotCol, err := s.replaySessionLeasesHasExecutionSlotTx(ctx, tx)
	if err != nil {
		return false, leaseTermChangeNotCommitted(err)
	}
	if hasSessionSlotCol {
		now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
		if err != nil {
			return false, leaseTermChangeNotCommitted(err)
		}
		ownerProcKey := ExecutionLeaseProcessKey(owner)
		sessionGuardQuery := `SELECT EXISTS (
			SELECT 1 FROM replay_session_leases
			WHERE execution_slot = ? AND expires_at > ?
			  AND (
				state = ?
				OR (state = ? AND (execution_lease_owner = '' OR ` + sqlLeaseOwnerProcessKey("execution_lease_owner") + ` = ?))
			  )
		)`
		if err := tx.QueryRowContext(ctx, sessionGuardQuery,
			slot, now, replaySessionStateActive, replaySessionStateRetained, ownerProcKey,
		).Scan(&busy); err != nil {
			return false, leaseTermChangeNotCommitted(err)
		}
		if busy {
			return false, nil
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE scheduler_leases SET expires_at = updated_at WHERE name = ? AND owner_id = ? AND generation = ?`, name, owner, generation); err != nil {
		return false, leaseTermChangeNotCommitted(err)
	}
	if err := commitLeaseTermChange(tx); err != nil {
		return false, err
	}
	return true, nil
}
