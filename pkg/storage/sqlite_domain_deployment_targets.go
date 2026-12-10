package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Both concrete stores satisfy the optional capability; Postgres reuses the
// same SQL through rewriteSQL.
var (
	_ DomainDeploymentTargetStore = (*SQLiteStore)(nil)
	_ DomainDeploymentTargetStore = (*PostgresStore)(nil)
)

const domainDeploymentTargetSelect = `SELECT domain_id, provider, COALESCE(default_cluster_id, ''),
	COALESCE(default_execution_target_id, ''),
	COALESCE(updated_by_subject, ''), created_at, updated_at
	FROM domain_deployment_targets`

// scanDomainDeploymentTarget is shared by Get and List so the two projections
// cannot drift (the fleetPoolSelect/scanFleetPool convention).
func scanDomainDeploymentTarget(row capacityRowScanner) (*DomainDeploymentTarget, error) {
	var target DomainDeploymentTarget
	if err := row.Scan(&target.DomainID, &target.Provider, &target.DefaultClusterID, &target.DefaultExecutionTargetID,
		&target.UpdatedBySubject, &target.CreatedAt, &target.UpdatedAt); err != nil {
		return nil, err
	}
	return &target, nil
}

// GetDomainDeploymentTarget returns nil with no error when the domain is
// unconstrained. Callers treat a nil target as "no constraint applies", which
// is the state of every domain until a superuser sets one.
func (s *SQLiteStore) GetDomainDeploymentTarget(domainID string) (*DomainDeploymentTarget, error) {
	target, err := scanDomainDeploymentTarget(
		s.db.QueryRow(domainDeploymentTargetSelect+` WHERE domain_id = ?`, strings.TrimSpace(domainID)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	allowed, err := s.listAllowedExecutionTargetIDs(target.DomainID)
	if err != nil {
		return nil, err
	}
	target.AllowedExecutionTargetIDs = allowed
	return target, nil
}

func (s *SQLiteStore) ListDomainDeploymentTargets() ([]*DomainDeploymentTarget, error) {
	rows, err := s.db.Query(domainDeploymentTargetSelect + ` ORDER BY domain_id ASC`)
	if err != nil {
		return nil, err
	}
	// Idempotent belt-and-braces: the explicit Close below is kept because it
	// surfaces the Close error, which a bare defer discards. The defer covers
	// the paths that never reach it — notably a panic in a scan helper, which
	// the controller recovers, pinning this connection for the process's life.
	defer rows.Close()
	targets := make([]*DomainDeploymentTarget, 0)
	for rows.Next() {
		target, err := scanDomainDeploymentTarget(rows)
		if err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, target := range targets {
		allowed, err := s.listAllowedExecutionTargetIDs(target.DomainID)
		if err != nil {
			return nil, err
		}
		target.AllowedExecutionTargetIDs = allowed
	}
	return targets, nil
}

func (s *SQLiteStore) listAllowedExecutionTargetIDs(domainID string) ([]string, error) {
	rows, err := s.db.Query(`SELECT execution_target_id FROM domain_execution_target_allowlist WHERE domain_id = ? ORDER BY execution_target_id`, strings.TrimSpace(domainID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// UpsertDomainDeploymentTargetIfUnchanged writes the target under an
// optimistic-concurrency check on updated_at, so two superusers editing the
// same domain cannot silently overwrite each other.
//
// A zero expectedUpdatedAt means "there must be no row yet". That makes a first
// write explicit rather than letting a stale client clobber a target someone
// else created in the meantime.
func (s *SQLiteStore) UpsertDomainDeploymentTargetIfUnchanged(target *DomainDeploymentTarget, expectedUpdatedAt time.Time) (bool, error) {
	held, saved, err := s.upsertDomainDeploymentTargetIfUnchangedInternal(context.Background(), target, expectedUpdatedAt, "", 0, false)
	if !held && err == nil {
		return false, nil
	}
	return saved, err
}

// UpsertDomainDeploymentTargetIfUnchangedIfLeaseHeld writes the target under
// optimistic concurrency while fenced by Primary slot-0 execution lease ownership.
func (s *SQLiteStore) UpsertDomainDeploymentTargetIfUnchangedIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, target *DomainDeploymentTarget, expectedUpdatedAt time.Time) (bool, bool, error) {
	return s.upsertDomainDeploymentTargetIfUnchangedInternal(ctx, target, expectedUpdatedAt, primaryOwnerID, primaryGeneration, true)
}

func (s *SQLiteStore) upsertDomainDeploymentTargetIfUnchangedInternal(ctx context.Context, target *DomainDeploymentTarget, expectedUpdatedAt time.Time, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool) (bool, bool, error) {
	if target == nil {
		return false, false, errors.New("deployment target is required")
	}
	if err := target.Validate(); err != nil {
		return false, false, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	if fencePrimary {
		held, err := schedulerLeaseTermHeldInTransactionContext(ctx, tx, s.db.dialect, ExecutionLeaseName, strings.TrimSpace(primaryOwnerID), primaryGeneration)
		if err != nil || !held {
			return false, false, err
		}
	}

	var currentUpdatedAt time.Time
	var currentUpdatedRaw string
	var currentCreatedAt time.Time
	// created_at is read here, in the same statement as the concurrency token,
	// rather than re-read after commit: a post-commit read that fails would
	// leave the caller holding a wrong CreatedAt with no error to notice.
	err = tx.QueryRowContext(ctx, `SELECT updated_at, CAST(updated_at AS TEXT), created_at FROM domain_deployment_targets WHERE domain_id = ?`,
		target.DomainID).Scan(&currentUpdatedAt, &currentUpdatedRaw, &currentCreatedAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if !expectedUpdatedAt.IsZero() {
			// The caller believed a target existed; it does not (or was
			// deleted). Refuse rather than resurrect it under stale intent.
			return true, false, nil
		}
		now := localVersionTimestamp()
		target.CreatedAt, target.UpdatedAt = now, now
		if _, err := tx.ExecContext(ctx, `INSERT INTO domain_deployment_targets (
				domain_id, provider, default_cluster_id, default_execution_target_id, updated_by_subject, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			target.DomainID, target.Provider, nullableClusterID(target.DefaultClusterID),
			nullableExecutionTargetID(target.DefaultExecutionTargetID), target.UpdatedBySubject, target.CreatedAt, target.UpdatedAt); err != nil {
			return true, false, err
		}
		if err := replaceAllowedExecutionTargetsTx(tx, target.DomainID, target.AllowedExecutionTargetIDs); err != nil {
			return true, false, err
		}
		if err := tx.Commit(); err != nil {
			return false, false, err
		}
		return true, true, nil
	case err != nil:
		return true, false, err
	}

	if expectedUpdatedAt.IsZero() || !currentUpdatedAt.Equal(expectedUpdatedAt) {
		return true, false, nil
	}
	target.UpdatedAt = localVersionTimestamp()
	result, err := tx.ExecContext(ctx, `UPDATE domain_deployment_targets SET
			provider = ?, default_cluster_id = ?, default_execution_target_id = ?, updated_by_subject = ?, updated_at = ?
		WHERE domain_id = ? AND CAST(updated_at AS TEXT) = ?`,
		target.Provider, nullableClusterID(target.DefaultClusterID), nullableExecutionTargetID(target.DefaultExecutionTargetID), target.UpdatedBySubject,
		target.UpdatedAt, target.DomainID, currentUpdatedRaw)
	if err != nil {
		return true, false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return true, false, err
	}
	if err := replaceAllowedExecutionTargetsTx(tx, target.DomainID, target.AllowedExecutionTargetIDs); err != nil {
		return true, false, err
	}
	target.CreatedAt = currentCreatedAt
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, true, nil
}

// nullableClusterID keeps default_cluster_id NULL rather than ” so the
// foreign key is satisfiable. SQLite runs with foreign_keys=ON, and an empty
// string references no cluster_connections row.
func nullableClusterID(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return strings.TrimSpace(value)
}

func nullableExecutionTargetID(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return strings.TrimSpace(value)
}

func replaceAllowedExecutionTargetsTx(tx *storeTx, domainID string, targetIDs []string) error {
	if _, err := tx.Exec(`DELETE FROM domain_execution_target_allowlist WHERE domain_id = ?`, strings.TrimSpace(domainID)); err != nil {
		return err
	}
	seen := make(map[string]struct{}, len(targetIDs))
	for _, rawID := range targetIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		if _, err := tx.Exec(`INSERT INTO domain_execution_target_allowlist (domain_id, execution_target_id) VALUES (?, ?)`, domainID, id); err != nil {
			return err
		}
	}
	return nil
}

// DeleteDomainDeploymentTarget removes the constraint. Deleting is always
// allowed: removing a constraint can only widen what a pool may do, so it can
// never put an existing pool into a conflicting state.
func (s *SQLiteStore) DeleteDomainDeploymentTarget(domainID string) error {
	_, err := s.deleteDomainDeploymentTargetInternal(context.Background(), domainID, "", 0, false)
	return err
}

// DeleteDomainDeploymentTargetIfLeaseHeld removes a domain deployment target
// while fenced by Primary slot-0 execution lease ownership.
func (s *SQLiteStore) DeleteDomainDeploymentTargetIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, domainID string) (bool, error) {
	return s.deleteDomainDeploymentTargetInternal(ctx, domainID, primaryOwnerID, primaryGeneration, true)
}

func (s *SQLiteStore) deleteDomainDeploymentTargetInternal(ctx context.Context, domainID, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if fencePrimary {
		held, err := schedulerLeaseTermHeldInTransactionContext(ctx, tx, s.db.dialect, ExecutionLeaseName, strings.TrimSpace(primaryOwnerID), primaryGeneration)
		if err != nil || !held {
			return false, err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM domain_execution_target_allowlist WHERE domain_id = ?`, strings.TrimSpace(domainID)); err != nil {
		return true, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM domain_deployment_targets WHERE domain_id = ?`, strings.TrimSpace(domainID)); err != nil {
		return true, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// ListFleetPoolsForDomain backs the conflict report shown when a superuser
// retargets a domain, and the refusal to delete a domain that still owns pools.
func (s *SQLiteStore) ListFleetPoolsForDomain(domainID string) ([]*FleetPool, error) {
	trimmed := strings.TrimSpace(domainID)
	if trimmed == "" {
		return nil, nil
	}
	rows, err := s.db.Query(fleetPoolSelect+` WHERE domain_id = ? ORDER BY name ASC`, trimmed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pools := make([]*FleetPool, 0)
	for rows.Next() {
		pool, err := scanFleetPool(rows)
		if err != nil {
			return nil, err
		}
		pools = append(pools, pool)
	}
	return pools, rows.Err()
}
