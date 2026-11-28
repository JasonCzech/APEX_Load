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
	tx, err := s.beginExecutionLeaseTermTransactionContext(ctx, name, owner, generation)
	if err != nil || tx == nil {
		return false, leaseTermChangeNotCommitted(err)
	}
	defer tx.Rollback()
	var busy bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM tests WHERE status IS NULL OR status NOT IN `+idleLeaseReleasableRunStatusIn+`)`, idleLeaseReleasableRunStatusArgs...).Scan(&busy); err != nil {
		return false, leaseTermChangeNotCommitted(err)
	}
	if busy {
		return false, nil
	}
	// An idle test may still own unpublished files on this leader's private
	// staging volume. Do not move collection/publication to a different replica
	// until that work is resolved (or collection explicitly exhausts its budget).
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM archive_finalization_jobs)
		OR EXISTS (SELECT 1`+currentArchiveCollection+` AND c.resolved = 0 AND c.exhausted = 0)`).Scan(&busy); err != nil {
		return false, leaseTermChangeNotCommitted(err)
	}
	if busy {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE scheduler_leases SET expires_at = updated_at WHERE name = ? AND owner_id = ? AND generation = ?`, name, owner, generation); err != nil {
		return false, leaseTermChangeNotCommitted(err)
	}
	if err := commitLeaseTermChange(tx); err != nil {
		return false, err
	}
	return true, nil
}
