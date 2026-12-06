package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrLeaseTermChangeNotCommitted marks an error of a lease term change
// (RotateSchedulerLeaseTerm, ReleaseSchedulerLeaseTermIfTestsIdle) that left
// the lease row unchanged: it happened before the commit, or the commit was
// refused at the writer's local deadline without being sent.
var ErrLeaseTermChangeNotCommitted = errors.New("scheduler lease term change was not committed")

func leaseTermChangeNotCommitted(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrLeaseTermChangeNotCommitted, err)
}

// commitLeaseTermChange commits a lease term change. A COMMIT refused at the
// writer's local lease deadline was rolled back without being sent, so it is
// reported as not committed; any other commit error is ambiguous.
func commitLeaseTermChange(tx *storeTx) error {
	err := tx.Commit()
	if errors.Is(err, ErrSchedulerLeaseLocalDeadline) {
		return leaseTermChangeNotCommitted(err)
	}
	return err
}

// RotateSchedulerLeaseTerm moves an exact, unexpired durable lease term to a
// fresh owner token one generation higher, in one transaction judged by the
// database clock. It is the same-controller counterpart of a takeover: the
// holder of (owner, generation) gets a new fencing term without the row ever
// becoming expired, so no other replica can acquire the lease in between and
// the holder's private archive staging never changes hands.
//
// The exact-term check runs first in the transaction (on PostgreSQL it locks
// the lease row, the lock order of fenced start commits), then the rotation
// refuses while any test is in a status the idle release also refuses, unless
// its id is in permittedActiveTestIDs: the caller lists only runs it hands to
// the new term for adoption, or whose load the generators have provably
// stopped. A start that commits first blocks the rotation; one that commits
// later is fenced by the rotated owner token.
//
// It reports false with a nil error when the term is not held (stale owner or
// generation, expired by the database clock), when an unpermitted test is
// active, or when the generation cannot advance. Unlike the idle release, it
// does not look at archive work: that stays on this controller either way.
// ctx bounds the whole transaction.
//
// Every error before the commit is wrapped in ErrLeaseTermChangeNotCommitted:
// the transaction rolled back and the old term is intact. Only an error from
// the commit itself is ambiguous.
func (s *SQLiteStore) RotateSchedulerLeaseTerm(ctx context.Context, name, owner string, generation uint64, newOwner string, ttl time.Duration, permittedActiveTestIDs []string) (bool, *SchedulerLease, error) {
	return s.RotateSchedulerLeaseTermAtLeast(ctx, name, owner, generation, newOwner, ttl, permittedActiveTestIDs, generation+1)
}

// RotateSchedulerLeaseTermAtLeast rotates this controller's unexpired term to
// newOwner with generation >= max(generation+1, minNewGeneration, clusterMax+1).
func (s *SQLiteStore) RotateSchedulerLeaseTermAtLeast(ctx context.Context, name, owner string, generation uint64, newOwner string, ttl time.Duration, permittedActiveTestIDs []string, minNewGeneration uint64) (bool, *SchedulerLease, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	name, owner, newOwner = strings.TrimSpace(name), strings.TrimSpace(owner), strings.TrimSpace(newOwner)
	slot, err := resolveFencedExecutionSlot(name)
	if err != nil {
		return false, nil, leaseTermChangeNotCommitted(err)
	}
	if newOwner == "" || newOwner == owner {
		return false, nil, leaseTermChangeNotCommitted(errors.New("scheduler lease rotation requires a new, different owner token"))
	}
	if ttl <= 0 {
		return false, nil, leaseTermChangeNotCommitted(errors.New("scheduler lease ttl must be positive"))
	}
	const maxLeaseGeneration = int64(^uint64(0) >> 1)
	if generation >= uint64(maxLeaseGeneration) {
		return false, nil, nil
	}
	targetGeneration := generation + 1
	if minNewGeneration > targetGeneration {
		targetGeneration = minNewGeneration
	}
	if targetGeneration > uint64(maxLeaseGeneration) {
		return false, nil, nil
	}
	tx, err := s.beginExecutionLeaseTermTransactionContext(ctx, name, owner, generation)
	if err != nil || tx == nil {
		return false, nil, leaseTermChangeNotCommitted(err)
	}
	defer tx.Rollback()
	if slot >= 1 {
		if s.db.dialect == storeDialectPostgres {
			var slotAware any
			if err := tx.QueryRowContext(ctx, `SELECT slot_aware FROM scheduler_leases WHERE name = ? FOR UPDATE`, ExecutionLeaseName).Scan(&slotAware); err != nil {
				return false, nil, leaseTermChangeNotCommitted(err)
			}
		}
		if _, err := refuseGrantedTestsForTermTx(ctx, tx, s.db.dialect, slot, owner, generation); err != nil {
			return false, nil, leaseTermChangeNotCommitted(err)
		}
	}
	// SCHEDULED and RESERVED runs hold no runtime yet: the new term takes them
	// over like any successor would. They still block the idle release.
	activeQuery := `SELECT EXISTS (SELECT 1 FROM tests WHERE execution_slot = ? AND (status IS NULL OR (status NOT IN ` + idleLeaseReleasableRunStatusIn + ` AND status NOT IN (?, ?)))`
	args := joinArgs([]any{slot}, idleLeaseReleasableRunStatusArgs, []any{"SCHEDULED", "RESERVED"})
	permitted := make([]any, 0, len(permittedActiveTestIDs))
	seen := make(map[string]struct{}, len(permittedActiveTestIDs))
	for _, id := range permittedActiveTestIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		permitted = append(permitted, id)
	}
	if len(permitted) > 0 {
		activeQuery += ` AND id NOT IN (` + strings.TrimSuffix(strings.Repeat("?, ", len(permitted)), ", ") + `)`
		args = append(args, permitted...)
	}
	activeQuery += `) OR EXISTS (SELECT 1 FROM tests WHERE grant_slot = ? AND placement_state = 'granted')`
	args = append(args, slot)
	var busy bool
	if err := tx.QueryRowContext(ctx, activeQuery, args...).Scan(&busy); err != nil {
		return false, nil, leaseTermChangeNotCommitted(err)
	}
	if busy {
		return false, nil, nil
	}
	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return false, nil, leaseTermChangeNotCommitted(fmt.Errorf("read scheduler database clock: %w", err))
	}
	if targetGeneration > generation+1 {
		var clusterMaxGen int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(generation), 0) FROM scheduler_leases WHERE name = ? OR name LIKE 'controller-execution-slot-%'`, ExecutionLeaseName).Scan(&clusterMaxGen); err != nil {
			return false, nil, leaseTermChangeNotCommitted(err)
		}
		if clusterMaxGen >= 0 && uint64(clusterMaxGen)+1 > targetGeneration {
			targetGeneration = uint64(clusterMaxGen) + 1
		}
		if targetGeneration > uint64(maxLeaseGeneration) {
			return false, nil, nil
		}
	}
	result, err := tx.ExecContext(ctx, `UPDATE scheduler_leases SET owner_id = ?, generation = ?, acquired_at = ?, expires_at = ?, updated_at = ?, slot_aware = ?
		WHERE name = ? AND owner_id = ? AND generation = ? AND expires_at > ? AND generation < ?`,
		newOwner, int64(targetGeneration), now, now.Add(ttl), now, true, name, owner, int64(generation), now, maxLeaseGeneration)
	if err != nil {
		return false, nil, leaseTermChangeNotCommitted(err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, nil, leaseTermChangeNotCommitted(err)
	}
	if affected != 1 {
		return false, nil, nil
	}
	var lease SchedulerLease
	var storedGeneration int64
	var slotAware any
	if err := tx.QueryRowContext(ctx, `SELECT name, owner_id, generation, acquired_at, expires_at, updated_at, COALESCE(slot_aware, 0) FROM scheduler_leases WHERE name = ? AND owner_id = ?`, name, newOwner).
		Scan(&lease.Name, &lease.OwnerID, &storedGeneration, &lease.AcquiredAt, &lease.ExpiresAt, &lease.UpdatedAt, &slotAware); err != nil {
		return false, nil, leaseTermChangeNotCommitted(err)
	}
	if storedGeneration <= 0 || uint64(storedGeneration) != targetGeneration {
		return false, nil, leaseTermChangeNotCommitted(fmt.Errorf("scheduler lease %q rotated to unexpected generation %d", name, storedGeneration))
	}
	lease.Generation = uint64(storedGeneration)
	lease.SlotAware = sqlBool(slotAware)
	if err := commitLeaseTermChange(tx); err != nil {
		return false, nil, err
	}
	return true, &lease, nil
}
