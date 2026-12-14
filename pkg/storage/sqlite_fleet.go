package storage

// SQLite store — fleet pools, generator metadata, and cloud provisioning.
// Same SQL serves the PostgreSQL backend via rewriteSQL.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

// ---- helpers -------------------------------------------------------------

func marshalTags(tags map[string]string) string {
	if len(tags) == 0 {
		return ""
	}
	encoded, err := json.Marshal(tags)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func unmarshalTags(raw string) map[string]string {
	if raw == "" || raw == "null" {
		return nil
	}
	var tags map[string]string
	if err := json.Unmarshal([]byte(raw), &tags); err != nil {
		return nil
	}
	return tags
}

// ---- fleet pools ---------------------------------------------------------

func (s *SQLiteStore) SaveFleetPool(pool *FleetPool) error {
	_, err := s.saveFleetPoolInternal(context.Background(), pool, "", 0, false)
	return err
}

// SaveFleetPoolIfLeaseHeld saves a fleet pool while fenced by Primary slot-0
// execution lease ownership.
func (s *SQLiteStore) SaveFleetPoolIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, pool *FleetPool) (bool, error) {
	return s.saveFleetPoolInternal(ctx, pool, primaryOwnerID, primaryGeneration, true)
}

func (s *SQLiteStore) saveFleetPoolInternal(ctx context.Context, pool *FleetPool, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool) (bool, error) {
	if pool == nil {
		return false, fmt.Errorf("fleet pool is required")
	}
	if pool.ExecutionSlot < 0 {
		return false, errors.New("fleet pool execution_slot cannot be negative")
	}
	if pool.Status == "" {
		pool.Status = "active"
	}
	normalizeFleetPoolPlacementDefaults(pool)
	now := localVersionTimestamp()
	if pool.CreatedAt.IsZero() {
		pool.CreatedAt = now
	}
	pool.UpdatedAt = now
	var preSlot int
	var preFound bool
	if scanErr := s.db.QueryRowContext(ctx, `SELECT COALESCE(execution_slot, 0) FROM fleet_pools WHERE id = ?`, pool.ID).Scan(&preSlot); scanErr == nil {
		preFound = true
	} else if !errors.Is(scanErr, sql.ErrNoRows) {
		return false, scanErr
	}
	prepSlots := []int{pool.ExecutionSlot}
	if preFound {
		prepSlots = []int{preSlot, pool.ExecutionSlot}
	}
	if err := ensureWorkerSlotLeasesExistBeforeTx(ctx, s.db, prepSlots); err != nil {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	held, prep, err := prepareWorkerSlotAndPrimaryLeasesForMutationTx(ctx, tx, s.db.dialect, prepSlots, primaryOwnerID, primaryGeneration, fencePrimary, false)
	if err != nil || !held {
		return false, err
	}
	lockResult, err := tx.ExecContext(ctx, `UPDATE fleet_pools SET updated_at = updated_at WHERE id = ?`, pool.ID)
	if err != nil {
		return true, err
	}
	existing, err := lockResult.RowsAffected()
	if err != nil {
		return true, err
	}
	if existing == 1 {
		var currentExecutionTargetID string
		var currentExecutionSlot int
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(execution_target_id, ''), COALESCE(execution_slot, 0) FROM fleet_pools WHERE id = ?`, pool.ID).Scan(&currentExecutionTargetID, &currentExecutionSlot); err != nil {
			return true, err
		}
		if currentExecutionSlot != pool.ExecutionSlot {
			return true, fmt.Errorf("%w: use RebindIdleFleetPoolSlotIfLeaseHeld to move pool %q from slot %d to slot %d", ErrFleetPoolPlacementChanged, pool.ID, currentExecutionSlot, pool.ExecutionSlot)
		}
		if strings.TrimSpace(currentExecutionTargetID) != strings.TrimSpace(pool.ExecutionTargetID) {
			if err := requireFleetPoolCapacityReleasedTx(tx, pool.ID); err != nil {
				return true, err
			}
			if strings.TrimSpace(pool.ExecutionTargetID) != "" {
				if err := lockAndVerifyExecutionTargetSlotTx(tx, pool.ExecutionTargetID, pool.ExecutionSlot); err != nil {
					return true, err
				}
			}
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO fleet_pools (
			id, name, description, cloud_provider, region, min_size, max_size, desired_size, status, tags_json,
			cluster_id, execution_target_id, execution_slot, allocation_json, domain_id, lifecycle_mode, warm_floor,
			readiness_timeout_seconds, idle_grace_seconds, runtime_profile_id, capacity_admission, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, description=excluded.description, cloud_provider=excluded.cloud_provider,
			region=excluded.region, min_size=excluded.min_size, max_size=excluded.max_size,
			desired_size=excluded.desired_size, status=excluded.status, tags_json=excluded.tags_json,
			cluster_id=excluded.cluster_id, execution_target_id=excluded.execution_target_id,
			execution_slot=excluded.execution_slot, allocation_json=excluded.allocation_json, domain_id=excluded.domain_id,
			lifecycle_mode=excluded.lifecycle_mode, warm_floor=excluded.warm_floor,
			readiness_timeout_seconds=excluded.readiness_timeout_seconds,
			idle_grace_seconds=excluded.idle_grace_seconds, runtime_profile_id=excluded.runtime_profile_id,
			capacity_admission=excluded.capacity_admission,
			updated_at=excluded.updated_at`,
		pool.ID, pool.Name, pool.Description, pool.CloudProvider, pool.Region, pool.MinSize, pool.MaxSize,
		pool.DesiredSize, pool.Status, marshalTags(pool.Tags), pool.ClusterID, pool.ExecutionTargetID,
		pool.ExecutionSlot, marshalAllocation(pool.Allocation), pool.DomainID, pool.LifecycleMode, pool.WarmFloor,
		pool.ReadinessTimeoutSeconds, pool.IdleGraceSeconds, pool.RuntimeProfileID, pool.CapacityAdmission,
		pool.CreatedAt, pool.UpdatedAt)
	if err != nil {
		return true, err
	}
	if existing == 0 && strings.TrimSpace(pool.ExecutionTargetID) != "" {
		if err := lockAndVerifyExecutionTargetSlotTx(tx, pool.ExecutionTargetID, pool.ExecutionSlot); err != nil {
			return true, err
		}
	}
	if existing == 0 && pool.ExecutionSlot >= 1 {
		if err := advanceWorkerSlotLeaseGenerationTx(ctx, tx, s.db.dialect, prep, pool.ExecutionSlot, false); err != nil {
			return true, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// CreateFleetPoolWithMembers creates the pool and its initial membership in a
// single transaction so a bad member cannot leave an orphaned partial pool.
func (s *SQLiteStore) CreateFleetPoolWithMembers(pool *FleetPool, members []*FleetPoolMember) error {
	_, err := s.createFleetPoolWithMembersInternal(context.Background(), pool, members, "", 0, false)
	return err
}

// CreateFleetPoolWithMembersIfLeaseHeld creates the pool and its initial
// membership while fenced by Primary slot-0 execution lease ownership.
func (s *SQLiteStore) CreateFleetPoolWithMembersIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, pool *FleetPool, members []*FleetPoolMember) (bool, error) {
	return s.createFleetPoolWithMembersInternal(ctx, pool, members, primaryOwnerID, primaryGeneration, true)
}

func (s *SQLiteStore) createFleetPoolWithMembersInternal(ctx context.Context, pool *FleetPool, members []*FleetPoolMember, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool) (bool, error) {
	if pool == nil || strings.TrimSpace(pool.ID) == "" {
		return false, errors.New("fleet pool id is required")
	}
	if strings.TrimSpace(pool.Name) == "" || strings.TrimSpace(pool.CloudProvider) == "" {
		return false, errors.New("fleet pool name and cloud provider are required")
	}
	if pool.Status == "" {
		pool.Status = "active"
	}
	normalizeFleetPoolPlacementDefaults(pool)
	now := localVersionTimestamp()
	if pool.CreatedAt.IsZero() {
		pool.CreatedAt = now
	}
	pool.UpdatedAt = now
	if err := ensureWorkerSlotLeasesExistBeforeTx(ctx, s.db, []int{pool.ExecutionSlot}); err != nil {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	held, prep, err := prepareWorkerSlotAndPrimaryLeasesForMutationTx(ctx, tx, s.db.dialect, []int{pool.ExecutionSlot}, primaryOwnerID, primaryGeneration, fencePrimary, false)
	if err != nil || !held {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO fleet_pools (
		id, name, description, cloud_provider, region, min_size, max_size, desired_size, status, tags_json,
		cluster_id, execution_target_id, execution_slot, allocation_json, domain_id, lifecycle_mode, warm_floor,
		readiness_timeout_seconds, idle_grace_seconds, runtime_profile_id, capacity_admission, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, pool.ID, pool.Name, pool.Description, pool.CloudProvider, pool.Region,
		pool.MinSize, pool.MaxSize, pool.DesiredSize, pool.Status, marshalTags(pool.Tags), pool.ClusterID,
		pool.ExecutionTargetID, pool.ExecutionSlot, marshalAllocation(pool.Allocation), pool.DomainID, pool.LifecycleMode, pool.WarmFloor,
		pool.ReadinessTimeoutSeconds, pool.IdleGraceSeconds, pool.RuntimeProfileID, pool.CapacityAdmission,
		pool.CreatedAt, pool.UpdatedAt); err != nil {
		return true, err
	}
	if strings.TrimSpace(pool.ExecutionTargetID) != "" {
		if err := lockAndVerifyExecutionTargetSlotTx(tx, pool.ExecutionTargetID, pool.ExecutionSlot); err != nil {
			return true, err
		}
	}
	if err := replaceFleetPoolMembersTx(tx, pool.ID, members); err != nil {
		return true, err
	}
	memberAddrs, err := queryFleetPoolStaticTargetsTx(ctx, tx, pool.ID)
	if err != nil {
		return true, err
	}
	if len(memberAddrs) > 0 {
		if err := validateCrossSlotStaticTargetsTx(ctx, tx, s.db.dialect, pool.ExecutionSlot, pool.ID, "", memberAddrs); err != nil {
			return true, err
		}
	}
	if err := advanceWorkerSlotLeaseGenerationTx(ctx, tx, s.db.dialect, prep, pool.ExecutionSlot, false); err != nil {
		return true, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func lockAndVerifyExecutionTargetSlotTx(tx *storeTx, targetID string, expectedSlot int) error {
	locked, err := lockExecutionTargetTx(tx, targetID)
	if err != nil {
		return err
	}
	if !locked {
		return errors.New("execution target does not exist")
	}
	var etSlot int
	if err := tx.QueryRow(`SELECT COALESCE(execution_slot, 0) FROM execution_targets WHERE id = ?`, strings.TrimSpace(targetID)).Scan(&etSlot); err != nil {
		return err
	}
	if etSlot != expectedSlot {
		return fmt.Errorf("%w: execution target %q belongs to execution slot %d, not slot %d", ErrFleetPoolRebindPoolBusy, targetID, etSlot, expectedSlot)
	}
	return nil
}

// UpdateFleetPoolIfUnchanged applies pool fields and an optional full member
// replacement under one optimistic transaction.
func (s *SQLiteStore) UpdateFleetPoolIfUnchanged(pool *FleetPool, members []*FleetPoolMember, replaceMembers bool, expectedUpdatedAt time.Time) (bool, error) {
	held, updated, err := s.updateFleetPoolIfUnchangedInternal(context.Background(), pool, members, replaceMembers, expectedUpdatedAt, "", 0, false)
	if !held && err == nil {
		return false, nil
	}
	return updated, err
}

// UpdateFleetPoolIfUnchangedIfLeaseHeld updates a fleet pool under optimistic
// concurrency while fenced by Primary slot-0 execution lease ownership.
func (s *SQLiteStore) UpdateFleetPoolIfUnchangedIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, pool *FleetPool, members []*FleetPoolMember, replaceMembers bool, expectedUpdatedAt time.Time) (bool, bool, error) {
	return s.updateFleetPoolIfUnchangedInternal(ctx, pool, members, replaceMembers, expectedUpdatedAt, primaryOwnerID, primaryGeneration, true)
}

func (s *SQLiteStore) updateFleetPoolIfUnchangedInternal(ctx context.Context, pool *FleetPool, members []*FleetPoolMember, replaceMembers bool, expectedUpdatedAt time.Time, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool) (bool, bool, error) {
	if pool == nil || strings.TrimSpace(pool.ID) == "" {
		return false, false, errors.New("fleet pool id is required")
	}
	if expectedUpdatedAt.IsZero() {
		return false, false, errors.New("expected fleet pool updated_at is required")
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
	var (
		currentUpdatedAt         time.Time
		currentUpdatedRaw        string
		currentExecutionTargetID string
		currentExecutionSlot     int
	)
	if err := tx.QueryRowContext(ctx, `SELECT updated_at, CAST(updated_at AS TEXT), COALESCE(execution_target_id, ''), COALESCE(execution_slot, 0) FROM fleet_pools WHERE id = ?`, pool.ID).Scan(&currentUpdatedAt, &currentUpdatedRaw, &currentExecutionTargetID, &currentExecutionSlot); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, false, nil
		}
		return true, false, err
	}
	if !currentUpdatedAt.Equal(expectedUpdatedAt) {
		return true, false, nil
	}
	if strings.TrimSpace(currentExecutionTargetID) != strings.TrimSpace(pool.ExecutionTargetID) {
		lockResult, err := tx.ExecContext(ctx, `UPDATE fleet_pools SET updated_at = updated_at WHERE id = ?`, pool.ID)
		if err != nil {
			return true, false, err
		}
		locked, err := lockResult.RowsAffected()
		if err != nil {
			return true, false, err
		}
		if locked != 1 {
			return true, false, nil
		}
		if err := requireFleetPoolCapacityReleasedTx(tx, pool.ID); err != nil {
			return true, false, err
		}
		if strings.TrimSpace(pool.ExecutionTargetID) != "" {
			if err := lockAndVerifyExecutionTargetSlotTx(tx, pool.ExecutionTargetID, currentExecutionSlot); err != nil {
				return true, false, err
			}
		}
	}
	pool.UpdatedAt = localVersionTimestamp()
	// domain_id MUST be in this SET list. This method writes exactly what it is
	// given, so omitting the column would silently reset a constrained pool to
	// unscoped on every unrelated edit — a silent widening of blast radius.
	normalizeFleetPoolPlacementDefaults(pool)
	result, err := tx.ExecContext(ctx, `UPDATE fleet_pools SET name = ?, description = ?, cloud_provider = ?, region = ?, min_size = ?, max_size = ?, desired_size = ?, status = ?, tags_json = ?, cluster_id = ?, execution_target_id = ?, allocation_json = ?, domain_id = ?, lifecycle_mode = ?, warm_floor = ?, readiness_timeout_seconds = ?, idle_grace_seconds = ?, runtime_profile_id = ?, capacity_admission = ?, updated_at = ?
		WHERE id = ? AND CAST(updated_at AS TEXT) = ?`, pool.Name, pool.Description, pool.CloudProvider, pool.Region, pool.MinSize, pool.MaxSize,
		pool.DesiredSize, pool.Status, marshalTags(pool.Tags), pool.ClusterID, pool.ExecutionTargetID,
		marshalAllocation(pool.Allocation), pool.DomainID, pool.LifecycleMode, pool.WarmFloor,
		pool.ReadinessTimeoutSeconds, pool.IdleGraceSeconds, pool.RuntimeProfileID, pool.CapacityAdmission,
		pool.UpdatedAt, pool.ID, currentUpdatedRaw)
	if err != nil {
		return true, false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return true, false, err
	}
	if replaceMembers {
		if err := replaceFleetPoolMembersTx(tx, pool.ID, members); err != nil {
			return true, false, err
		}
		memberAddrs, err := queryFleetPoolStaticTargetsTx(ctx, tx, pool.ID)
		if err != nil {
			return true, false, err
		}
		if len(memberAddrs) > 0 {
			if err := validateCrossSlotStaticTargetsTx(ctx, tx, s.db.dialect, currentExecutionSlot, pool.ID, "", memberAddrs); err != nil {
				return true, false, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, true, nil
}

// UpdateFleetPoolDesiredSize updates only provisioner-owned state so a scaling
// completion cannot restore stale administrator fields.
func (s *SQLiteStore) UpdateFleetPoolDesiredSize(id string, desiredSize int, updatedAt time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE fleet_pools SET desired_size = ?, updated_at = ? WHERE id = ?`, desiredSize, updatedAt, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

const fleetPoolSelect = `SELECT id, name, COALESCE(description, ''), cloud_provider, COALESCE(region, ''),
	min_size, max_size, desired_size, COALESCE(status, 'active'), COALESCE(tags_json, ''),
	COALESCE(cluster_id, ''), COALESCE(execution_target_id, ''), COALESCE(execution_slot, 0), COALESCE(allocation_json, ''),
	COALESCE(domain_id, ''), COALESCE(lifecycle_mode, 'standing'), COALESCE(warm_floor, 0),
	COALESCE(readiness_timeout_seconds, 300), COALESCE(idle_grace_seconds, 300),
	COALESCE(runtime_profile_id, ''), COALESCE(capacity_admission, 'strict'), created_at, updated_at
	FROM fleet_pools`

func scanFleetPool(row capacityRowScanner) (*FleetPool, error) {
	var pool FleetPool
	var tagsJSON string
	var allocationJSON string
	if err := row.Scan(&pool.ID, &pool.Name, &pool.Description, &pool.CloudProvider, &pool.Region,
		&pool.MinSize, &pool.MaxSize, &pool.DesiredSize, &pool.Status, &tagsJSON,
		&pool.ClusterID, &pool.ExecutionTargetID, &pool.ExecutionSlot, &allocationJSON, &pool.DomainID,
		&pool.LifecycleMode, &pool.WarmFloor, &pool.ReadinessTimeoutSeconds, &pool.IdleGraceSeconds,
		&pool.RuntimeProfileID, &pool.CapacityAdmission, &pool.CreatedAt, &pool.UpdatedAt); err != nil {
		return nil, err
	}
	pool.Tags = unmarshalTags(tagsJSON)
	pool.Allocation = unmarshalAllocation(allocationJSON)
	return &pool, nil
}

func normalizeFleetPoolPlacementDefaults(pool *FleetPool) {
	if pool == nil {
		return
	}
	if strings.TrimSpace(pool.LifecycleMode) == "" {
		pool.LifecycleMode = FleetLifecycleStanding
	}
	if pool.ReadinessTimeoutSeconds <= 0 {
		pool.ReadinessTimeoutSeconds = 300
	}
	if pool.IdleGraceSeconds <= 0 {
		pool.IdleGraceSeconds = 300
	}
	if strings.TrimSpace(pool.CapacityAdmission) == "" {
		pool.CapacityAdmission = CapacityAdmissionStrict
	}
}

func (s *SQLiteStore) GetFleetPool(id string) (*FleetPool, error) {
	pool, err := scanFleetPool(s.db.QueryRow(fleetPoolSelect+` WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	members, err := s.ListFleetPoolMembers(id)
	if err != nil {
		return nil, err
	}
	pool.Members = members
	return pool, nil
}

func (s *SQLiteStore) ListFleetPools(limit int, offset int) ([]*FleetPool, error) {
	query := fleetPoolSelect + ` ORDER BY created_at DESC`
	args := []any{}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
		if offset > 0 {
			query += ` OFFSET ?`
			args = append(args, offset)
		}
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	// Idempotent belt-and-braces: the explicit Close below is kept because it
	// surfaces the Close error, which a bare defer discards. The defer covers
	// the paths that never reach it — notably a panic in a scan helper, which
	// the controller recovers, pinning this connection for the process's life.
	defer rows.Close()
	pools := make([]*FleetPool, 0)
	for rows.Next() {
		pool, err := scanFleetPool(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		pools = append(pools, pool)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if err := s.populateFleetPoolsMembersBatch(pools); err != nil {
		return nil, err
	}
	return pools, nil
}

func (s *SQLiteStore) populateFleetPoolsMembersBatch(pools []*FleetPool) error {
	if len(pools) == 0 {
		return nil
	}
	byPoolID := make(map[string]*FleetPool, len(pools))
	placeholders := make([]string, 0, len(pools))
	args := make([]any, 0, len(pools))
	for _, pool := range pools {
		if pool == nil {
			continue
		}
		pool.Members = make([]*FleetPoolMember, 0)
		if _, seen := byPoolID[pool.ID]; !seen {
			byPoolID[pool.ID] = pool
			placeholders = append(placeholders, "?")
			args = append(args, pool.ID)
		}
	}
	if len(args) == 0 {
		return nil
	}
	query := `SELECT id, pool_id, generator_id, target, COALESCE(status, ''), joined_at
		FROM fleet_pool_members WHERE pool_id IN (` + strings.Join(placeholders, ",") + `) ORDER BY pool_id ASC, joined_at ASC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m FleetPoolMember
		if err := rows.Scan(&m.ID, &m.PoolID, &m.GeneratorID, &m.Target, &m.Status, &m.JoinedAt); err != nil {
			return err
		}
		if p := byPoolID[m.PoolID]; p != nil {
			p.Members = append(p.Members, &m)
		}
	}
	return rows.Err()
}

func (s *SQLiteStore) DeleteFleetPool(id string) error {
	_, err := s.deleteFleetPoolInternal(context.Background(), id, "", 0, false)
	return err
}

// DeleteFleetPoolIfLeaseHeld removes a fleet pool while fenced by Primary
// slot-0 execution lease ownership.
func (s *SQLiteStore) DeleteFleetPoolIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, id string) (bool, error) {
	return s.deleteFleetPoolInternal(ctx, id, primaryOwnerID, primaryGeneration, true)
}

func (s *SQLiteStore) deleteFleetPoolInternal(ctx context.Context, id, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool) (bool, error) {
	// Application-level integrity (SQLite FK enforcement is not relied upon):
	// detach members and generator metadata before removing the pool. All three
	// writes run in one transaction so a mid-cascade failure cannot leave orphaned
	// members or generator_metadata referencing a deleted pool (matches the
	// DeleteScenario cascade convention).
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
	// Lock the pool row against CreateProvisioningRequestIfAbsent. Whichever
	// operation wins first establishes the invariant: deletion either prevents
	// the request from being created, or observes it and refuses to orphan an
	// external scale attempt.
	result, err := tx.ExecContext(ctx, `UPDATE fleet_pools SET updated_at = updated_at WHERE id = ?`, id)
	if err != nil {
		return true, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return true, err
	}
	if affected != 1 {
		return true, sql.ErrNoRows
	}
	if err := requireFleetPoolCapacityReleasedTx(tx, id); err != nil {
		return true, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE generator_metadata SET fleet_pool_id = NULL, updated_at = ? WHERE fleet_pool_id = ?`, time.Now(), id); err != nil {
		return true, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM fleet_pool_members WHERE pool_id = ?`, id); err != nil {
		return true, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM fleet_pools WHERE id = ?`, id); err != nil {
		return true, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// requireFleetPoolCapacityReleasedTx keeps the durable pool-to-provider binding
// stable until every provider operation and billed instance is known to be
// terminal. Callers must lock the pool row before invoking it.
func requireFleetPoolCapacityReleasedTx(tx *storeTx, id string) error {
	var activeRequests int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM provisioning_requests
		WHERE fleet_pool_id = ? AND LOWER(TRIM(COALESCE(status, ''))) NOT IN `+provisioningRequestFinishedIn, joinArgs([]any{id}, provisioningRequestFinishedArgs)...).Scan(&activeRequests); err != nil {
		return err
	}
	if activeRequests > 0 {
		return ErrFleetPoolHasActiveProvisioning
	}
	var standingCapacity int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM fleet_pools AS pool
		JOIN execution_targets AS target ON target.id = pool.execution_target_id
		WHERE pool.id = ?
		  AND target.kind IN ('azure_container_apps', 'aws_ecs_fargate')
		  AND COALESCE(target.standing_owner, 'apex') = 'apex'
		  AND (
			COALESCE(pool.desired_size, 0) > 0 OR COALESCE(pool.warm_floor, 0) > 0
			OR COALESCE((
				SELECT request.desired_count FROM provisioning_requests AS request
				WHERE request.fleet_pool_id = pool.id
				  AND request.execution_target_id = target.id
				  AND LOWER(TRIM(COALESCE(request.status, ''))) = 'success'
				  AND COALESCE(request.idempotency_key, '') NOT LIKE 'run-%'
				ORDER BY request.updated_at DESC, request.id DESC LIMIT 1
			), 0) > 0
			OR EXISTS (
				SELECT 1 FROM provisioning_requests AS failed
				WHERE failed.fleet_pool_id = pool.id
				  AND failed.execution_target_id = target.id
				  AND COALESCE(failed.idempotency_key, '') NOT LIKE 'run-%'
				  AND (
					LOWER(COALESCE(failed.last_error, '')) LIKE '%provider cleanup failed%'
					OR LOWER(COALESCE(failed.last_error, '')) LIKE '%provider cancellation failed%'
				  )
				  AND NOT EXISTS (
					SELECT 1 FROM provisioning_requests AS cleared
					WHERE cleared.fleet_pool_id = pool.id
					  AND cleared.execution_target_id = target.id
					  AND LOWER(TRIM(COALESCE(cleared.status, ''))) = 'success'
					  AND COALESCE(cleared.idempotency_key, '') NOT LIKE 'run-%'
					  AND cleared.desired_count = 0
					  AND cleared.updated_at > failed.updated_at
				  )
			)
		  )`, id).Scan(&standingCapacity); err != nil {
		return err
	}
	if standingCapacity > 0 {
		return ErrFleetPoolHasLiveCapacity
	}
	var liveCapacity int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM capacity_instance_intents
		WHERE fleet_pool_id = ? AND LOWER(TRIM(COALESCE(state, ''))) != 'terminated'`, id).Scan(&liveCapacity); err != nil {
		return err
	}
	if liveCapacity > 0 {
		return ErrFleetPoolHasLiveCapacity
	}
	return nil
}

// SaveFleetPoolMembers replaces a pool's entire membership: it clears existing
// rows then inserts the supplied set. The ON CONFLICT clause is not redundant —
// it tolerates duplicate generator_ids within the input slice. The clear+insert
// runs in one transaction so a failed insert cannot leave the pool with the old
// membership wiped and the new set only partially applied.
func (s *SQLiteStore) SaveFleetPoolMembers(poolID string, members []*FleetPoolMember) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := replaceFleetPoolMembersTx(tx, poolID, members); err != nil {
		return err
	}
	return tx.Commit()
}

func replaceFleetPoolMembersTx(tx *storeTx, poolID string, members []*FleetPoolMember) error {
	if _, err := tx.Exec(`DELETE FROM fleet_pool_members WHERE pool_id = ?`, poolID); err != nil {
		return err
	}
	// Release the legacy metadata pointer for generators this replace drops.
	// Without it the members table says the generator is free while the pointer
	// still names this pool, so it would be counted in the pool's runtime
	// targets and simultaneously claimable by another pool.
	retained := make(map[string]struct{}, len(members))
	for _, m := range members {
		if m != nil {
			retained[m.GeneratorID] = struct{}{}
		}
	}
	rows, err := tx.Query(`SELECT generator_id FROM generator_metadata WHERE fleet_pool_id = ?`, poolID)
	if err != nil {
		return err
	}
	// Idempotent belt-and-braces: the explicit Close below is kept because it
	// surfaces the Close error, which a bare defer discards. The defer covers
	// the paths that never reach it — notably a panic in a scan helper, which
	// the controller recovers, pinning this connection for the process's life.
	defer rows.Close()
	orphaned := make([]string, 0)
	for rows.Next() {
		var generatorID string
		if err := rows.Scan(&generatorID); err != nil {
			rows.Close()
			return err
		}
		if _, keep := retained[generatorID]; !keep {
			orphaned = append(orphaned, generatorID)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, generatorID := range orphaned {
		if _, err := tx.Exec(`UPDATE generator_metadata SET fleet_pool_id = NULL WHERE generator_id = ?`, generatorID); err != nil {
			return err
		}
	}
	for _, m := range members {
		if m == nil {
			continue
		}
		if m.JoinedAt.IsZero() {
			m.JoinedAt = time.Now()
		}
		if m.Status == "" {
			m.Status = "provisioned"
		}
		if _, err := tx.Exec(`INSERT INTO fleet_pool_members (id, pool_id, generator_id, target, status, joined_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(pool_id, generator_id) DO UPDATE SET
				target=excluded.target, status=excluded.status`,
			m.ID, poolID, m.GeneratorID, m.Target, m.Status, m.JoinedAt); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLiteStore) ListFleetPoolMembers(poolID string) ([]*FleetPoolMember, error) {
	rows, err := s.db.Query(`SELECT id, pool_id, generator_id, target, COALESCE(status, ''), joined_at
		FROM fleet_pool_members WHERE pool_id = ? ORDER BY joined_at ASC`, poolID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	members := make([]*FleetPoolMember, 0)
	for rows.Next() {
		var m FleetPoolMember
		if err := rows.Scan(&m.ID, &m.PoolID, &m.GeneratorID, &m.Target, &m.Status, &m.JoinedAt); err != nil {
			return nil, err
		}
		members = append(members, &m)
	}
	return members, rows.Err()
}

// ---- generator metadata --------------------------------------------------

func (s *SQLiteStore) SaveGeneratorMetadata(metadata *GeneratorMetadata) error {
	if metadata == nil || strings.TrimSpace(metadata.GeneratorID) == "" {
		return fmt.Errorf("generator metadata requires a generator_id")
	}
	now := time.Now()
	if metadata.CreatedAt.IsZero() {
		metadata.CreatedAt = now
	}
	metadata.UpdatedAt = now
	cordoned := 0
	if metadata.Cordoned {
		cordoned = 1
	}
	_, err := s.db.Exec(`INSERT INTO generator_metadata (
			generator_id, target, fleet_pool_id, region, provider_id, provider_status, cordoned, tags_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(generator_id) DO UPDATE SET
			target=excluded.target, fleet_pool_id=excluded.fleet_pool_id, region=excluded.region,
			provider_id=excluded.provider_id, provider_status=excluded.provider_status, cordoned=excluded.cordoned,
			tags_json=excluded.tags_json, updated_at=excluded.updated_at`,
		metadata.GeneratorID, metadata.Target, nullableStringPointer(metadata.FleetPoolID), metadata.Region, metadata.ProviderID,
		metadata.ProviderStatus, cordoned, marshalTags(metadata.Tags), metadata.CreatedAt, metadata.UpdatedAt)
	return err
}

// PatchGeneratorMetadata applies only supplied fields in one SQL statement.
// Concurrent PATCH requests therefore merge instead of restoring one another's
// fields from stale read-modify-write snapshots.
func (s *SQLiteStore) PatchGeneratorMetadata(generatorID string, patch GeneratorMetadataPatch) (*GeneratorMetadata, error) {
	_, meta, err := s.patchGeneratorMetadata(context.Background(), generatorID, patch, nil, nil)
	return meta, err
}

// PatchGeneratorMetadataIfLeaseTermHeld applies a generator metadata patch
// while fenced by the given execution lease term. Returns held=false cleanly
// if the lease term is no longer active.
func (s *SQLiteStore) PatchGeneratorMetadataIfLeaseTermHeld(ctx context.Context, leaseName, ownerID string, generation uint64, generatorID string, patch GeneratorMetadataPatch) (bool, *GeneratorMetadata, error) {
	return s.patchGeneratorMetadata(ctx, generatorID, patch, func(tx *storeTx) (bool, error) {
		if strings.TrimSpace(leaseName) == "" {
			return false, errors.New("execution lease name is required")
		}
		return schedulerLeaseTermHeldInTransactionContext(ctx, tx, s.db.dialect, leaseName, strings.TrimSpace(ownerID), generation)
	}, nil)
}

// PatchGeneratorMetadataIfCapacityAttemptHeld keeps membership changes in the
// same transaction as the original attempt and execution-term ownership check.
// Lock order: Rank 1/2 (scheduler_leases) -> Rank 4a (fleet_pools) -> Rank 4c (provisioning_requests).
func (s *SQLiteStore) PatchGeneratorMetadataIfCapacityAttemptHeld(generatorID string, patch GeneratorMetadataPatch, requestID, attemptToken, leaseName, leaseOwnerID string, leaseGeneration uint64) (*GeneratorMetadata, error) {
	held, meta, err := s.patchGeneratorMetadata(context.Background(), generatorID, patch, func(tx *storeTx) (bool, error) {
		if leaseName != "" {
			ok, err := schedulerLeaseTermHeldInTransaction(tx, s.db.dialect, leaseName, leaseOwnerID, leaseGeneration)
			if err != nil {
				return false, err
			}
			if !ok {
				return false, errors.New("capacity execution term changed")
			}
		}
		return true, nil
	}, func(tx *storeTx) error {
		held, err := capacityAttemptHeldInTransaction(tx, s.db.dialect, requestID, attemptToken)
		if err != nil {
			return err
		}
		if !held {
			return errors.New("capacity operation changed concurrently")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !held {
		return nil, errors.New("capacity execution term changed")
	}
	return meta, nil
}

func (s *SQLiteStore) patchGeneratorMetadata(ctx context.Context, generatorID string, patch GeneratorMetadataPatch, checkLease func(*storeTx) (bool, error), checkAttempt func(*storeTx) error) (bool, *GeneratorMetadata, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	generatorID = strings.TrimSpace(generatorID)
	if generatorID == "" {
		return false, nil, errors.New("generator id is required")
	}
	now := time.Now()
	flag := func(value bool) int {
		if value {
			return 1
		}
		return 0
	}
	value := func(input *string) any {
		if input == nil {
			return ""
		}
		return *input
	}
	var fleetPoolID any
	if patch.FleetPoolID != nil {
		fleetPoolID = nullableString(*patch.FleetPoolID)
	}
	cordoned := 0
	if patch.Cordoned != nil && *patch.Cordoned {
		cordoned = 1
	}
	tagsJSON := marshalTags(patch.Tags)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, nil, err
	}
	defer tx.Rollback()
	if checkLease != nil {
		held, err := checkLease(tx)
		if err != nil || !held {
			return false, nil, err
		}
	}
	var existingPoolID string
	if scanErr := tx.QueryRowContext(ctx, `SELECT COALESCE(
		NULLIF(TRIM((SELECT fleet_pool_id FROM generator_metadata WHERE generator_id = ?)), ''),
		COALESCE((SELECT pool_id FROM fleet_pool_members WHERE generator_id = ? LIMIT 1), '')
	)`, generatorID, generatorID).Scan(&existingPoolID); scanErr != nil && !errors.Is(scanErr, sql.ErrNoRows) {
		return true, nil, scanErr
	}
	existingPoolID = strings.TrimSpace(existingPoolID)
	targetPoolID := ""
	if patch.FleetPoolIDSet && patch.FleetPoolID != nil {
		targetPoolID = strings.TrimSpace(*patch.FleetPoolID)
	}
	// Lock Rank 4a (fleet_pools) in deterministic lexical order BEFORE any Rank 4c
	// (provisioning_requests) lock in checkAttempt to prevent 4c -> 4a deadlocks.
	poolsToLock := make([]string, 0, 2)
	if existingPoolID != "" {
		poolsToLock = append(poolsToLock, existingPoolID)
	}
	if targetPoolID != "" && targetPoolID != existingPoolID {
		poolsToLock = append(poolsToLock, targetPoolID)
	}
	sort.Strings(poolsToLock)
	lockedPools := make(map[string]struct{}, len(poolsToLock))
	for _, pid := range poolsToLock {
		result, err := tx.ExecContext(ctx, `UPDATE fleet_pools SET updated_at = updated_at WHERE id = ?`, pid)
		if err != nil {
			return true, nil, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return true, nil, err
		}
		if pid == targetPoolID && affected != 1 {
			return true, nil, sql.ErrNoRows
		}
		if affected == 1 {
			lockedPools[pid] = struct{}{}
		}
	}
	if checkAttempt != nil {
		if err := checkAttempt(tx); err != nil {
			return true, nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO generator_metadata (
		generator_id, target, fleet_pool_id, region, provider_id, provider_status, cordoned, tags_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(generator_id) DO UPDATE SET
			target=CASE WHEN ? = 1 THEN excluded.target ELSE generator_metadata.target END,
			fleet_pool_id=CASE WHEN ? = 1 THEN excluded.fleet_pool_id ELSE generator_metadata.fleet_pool_id END,
			region=CASE WHEN ? = 1 THEN excluded.region ELSE generator_metadata.region END,
			provider_id=CASE WHEN ? = 1 THEN excluded.provider_id ELSE generator_metadata.provider_id END,
			provider_status=CASE WHEN ? = 1 THEN excluded.provider_status ELSE generator_metadata.provider_status END,
			cordoned=CASE WHEN ? = 1 THEN excluded.cordoned ELSE generator_metadata.cordoned END,
			tags_json=CASE WHEN ? = 1 THEN excluded.tags_json ELSE generator_metadata.tags_json END,
			updated_at=excluded.updated_at`,
		generatorID, value(patch.Target), fleetPoolID, value(patch.Region), value(patch.ProviderID), value(patch.ProviderStatus), cordoned, tagsJSON, now, now,
		flag(patch.Target != nil), flag(patch.FleetPoolIDSet), flag(patch.Region != nil), flag(patch.ProviderID != nil), flag(patch.ProviderStatus != nil), flag(patch.Cordoned != nil), flag(patch.TagsSet)); err != nil {
		return true, nil, err
	}
	// fleet_pool_members is the authoritative membership record, so a pool
	// change made through generator metadata has to land there too. Without
	// this the two sources drift and the one-generator-one-pool index never
	// sees the binding.
	if patch.FleetPoolIDSet {
		if err := syncGeneratorPoolMembershipTx(tx, generatorID, patch.FleetPoolID); err != nil {
			return true, nil, err
		}
	}
	var metaTarget, memberTarget, effectivePoolID string
	var effectiveSlot int
	if scanErr := tx.QueryRowContext(ctx, `SELECT COALESCE(g.target, ''), COALESCE(m.target, ''), p.id, COALESCE(p.execution_slot, 0)
		FROM generator_metadata g
		LEFT JOIN fleet_pool_members m ON m.generator_id = g.generator_id
		JOIN fleet_pools p ON p.id = COALESCE(NULLIF(TRIM(g.fleet_pool_id), ''), m.pool_id)
		WHERE g.generator_id = ?
		LIMIT 1`, generatorID).Scan(&metaTarget, &memberTarget, &effectivePoolID, &effectiveSlot); scanErr == nil {
		if effectivePoolID != "" {
			if _, alreadyLocked := lockedPools[effectivePoolID]; !alreadyLocked {
				if _, lockErr := tx.ExecContext(ctx, `UPDATE fleet_pools SET updated_at = updated_at WHERE id = ?`, effectivePoolID); lockErr != nil {
					return true, nil, lockErr
				}
				if slotErr := tx.QueryRowContext(ctx, `SELECT COALESCE(execution_slot, 0) FROM fleet_pools WHERE id = ?`, effectivePoolID).Scan(&effectiveSlot); slotErr != nil {
					return true, nil, slotErr
				}
			}
		}
		var candidates []string
		for _, candidate := range []string{metaTarget, memberTarget} {
			if key := canonicalStorageGeneratorTargetKey(candidate); key != "" {
				candidates = append(candidates, candidate)
			}
		}
		if len(candidates) > 0 {
			if err := validateCrossSlotStaticTargetsTx(ctx, tx, s.db.dialect, effectiveSlot, effectivePoolID, "", candidates); err != nil {
				return true, nil, err
			}
		}
	} else if !errors.Is(scanErr, sql.ErrNoRows) {
		return true, nil, scanErr
	}
	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	meta, getErr := s.GetGeneratorMetadata(generatorID)
	return true, meta, getErr
}

// syncGeneratorPoolMembershipTx mirrors a generator's metadata pool pointer into
// fleet_pool_members. A nil poolID clears membership.
//
// A unique-index violation means another pool already owns the generator; it is
// translated to ErrGeneratorAlreadyInPool so callers can answer 409 rather than
// leaking a driver error. This is the backstop behind the API's pre-check.
func syncGeneratorPoolMembershipTx(tx *storeTx, generatorID string, poolID *string) error {
	if poolID == nil || strings.TrimSpace(*poolID) == "" {
		_, err := tx.Exec(`DELETE FROM fleet_pool_members WHERE generator_id = ?`, generatorID)
		return err
	}
	pool := strings.TrimSpace(*poolID)
	var target string
	if err := tx.QueryRow(`SELECT COALESCE(target, '') FROM generator_metadata WHERE generator_id = ?`,
		generatorID).Scan(&target); err != nil && err != sql.ErrNoRows {
		return err
	}
	// Upsert on (pool_id, generator_id) the same way replaceFleetPoolMembersTx
	// does, so re-patching a generator's target does not reset joined_at and
	// reorder ListFleetPoolMembers. A generator held by a DIFFERENT pool misses
	// this conflict target and trips the unique index on generator_id instead,
	// which is the cross-pool rejection.
	if _, err := tx.Exec(`INSERT INTO fleet_pool_members (id, pool_id, generator_id, target, status, joined_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(pool_id, generator_id) DO UPDATE SET target=excluded.target`,
		uuid.New().String(), pool, generatorID, target, "provisioned", time.Now()); err != nil {
		if isUniqueConstraintErr(err) {
			return ErrGeneratorAlreadyInPool
		}
		return err
	}
	return nil
}

// isUniqueConstraintErr matches both dialects' unique-violation text, since the
// storage layer talks to SQLite and PostgreSQL through the same driver surface.
func isUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "unique constraint") || strings.Contains(message, "unique index") ||
		strings.Contains(message, "duplicate key")
}

// isForeignKeyConstraintErr matches both dialects' foreign-key violation by
// error code: SQLite's extended SQLITE_CONSTRAINT_FOREIGNKEY (787) and
// PostgreSQL's foreign_key_violation (23503).
func isForeignKeyConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) && coded.Code() == sqliteConstraintForeignKey {
		return true
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// sqliteConstraintForeignKey is SQLITE_CONSTRAINT_FOREIGNKEY, the extended
// result code of a foreign-key violation.
const sqliteConstraintForeignKey = 787

const generatorMetadataSelect = `SELECT generator_id, COALESCE(target, ''), fleet_pool_id, COALESCE(region, ''),
	COALESCE(provider_id, ''), COALESCE(provider_status, ''), COALESCE(cordoned, 0), COALESCE(tags_json, ''), created_at, updated_at
	FROM generator_metadata`

func scanGeneratorMetadata(row capacityRowScanner) (*GeneratorMetadata, error) {
	var m GeneratorMetadata
	var tagsJSON string
	var cordoned int
	if err := row.Scan(&m.GeneratorID, &m.Target, &m.FleetPoolID, &m.Region, &m.ProviderID,
		&m.ProviderStatus, &cordoned, &tagsJSON, &m.CreatedAt, &m.UpdatedAt); err != nil {
		return nil, err
	}
	m.Cordoned = cordoned != 0
	m.Tags = unmarshalTags(tagsJSON)
	return &m, nil
}

func (s *SQLiteStore) GetGeneratorMetadata(generatorID string) (*GeneratorMetadata, error) {
	return scanGeneratorMetadata(s.db.QueryRow(generatorMetadataSelect+` WHERE generator_id = ?`, generatorID))
}

func (s *SQLiteStore) ListGeneratorMetadata(limit int, offset int) ([]*GeneratorMetadata, error) {
	query := generatorMetadataSelect + ` ORDER BY generator_id ASC`
	args := []any{}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
		if offset > 0 {
			query += ` OFFSET ?`
			args = append(args, offset)
		}
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]*GeneratorMetadata, 0)
	for rows.Next() {
		m, err := scanGeneratorMetadata(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, m)
	}
	return items, rows.Err()
}

func (s *SQLiteStore) DeleteGeneratorMetadata(generatorID string) error {
	_, err := s.db.Exec(`DELETE FROM generator_metadata WHERE generator_id = ?`, generatorID)
	return err
}

// DeleteGeneratorMetadataIfLeaseTermHeld removes generator metadata while
// fenced by the given execution lease term.
func (s *SQLiteStore) DeleteGeneratorMetadataIfLeaseTermHeld(ctx context.Context, leaseName, ownerID string, generation uint64, generatorID string) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(leaseName) == "" {
		return false, errors.New("execution lease name is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	held, err := schedulerLeaseTermHeldInTransactionContext(ctx, tx, s.db.dialect, leaseName, strings.TrimSpace(ownerID), generation)
	if err != nil || !held {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM generator_metadata WHERE generator_id = ?`, generatorID); err != nil {
		return true, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// ---- provisioning requests + events --------------------------------------

func (s *SQLiteStore) SaveProvisioningRequest(req *ProvisioningRequest) error {
	if req == nil {
		return fmt.Errorf("provisioning request is required")
	}
	if req.Status == "" {
		req.Status = "pending"
	}
	if req.Revision < 1 {
		req.Revision = 1
	}
	now := time.Now()
	if req.CreatedAt.IsZero() {
		req.CreatedAt = now
	}
	req.UpdatedAt = now
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO provisioning_requests (
			id, revision, attempt_token, fleet_pool_id, project_id, status, desired_count,
			execution_target_id, provider_operation_id, idempotency_key, observed_count, ready_count,
			pending_count, draining_count, failed_count, deadline_at, last_error,
			reason, requested_by_subject, execution_slot, created_at, updated_at, completed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			revision=excluded.revision, attempt_token=excluded.attempt_token,
			fleet_pool_id=excluded.fleet_pool_id, project_id=excluded.project_id, status=excluded.status,
			desired_count=excluded.desired_count, execution_target_id=excluded.execution_target_id,
			provider_operation_id=excluded.provider_operation_id, idempotency_key=excluded.idempotency_key,
			observed_count=excluded.observed_count, ready_count=excluded.ready_count,
			pending_count=excluded.pending_count, draining_count=excluded.draining_count,
			failed_count=excluded.failed_count, deadline_at=excluded.deadline_at, last_error=excluded.last_error,
			reason=excluded.reason,
			requested_by_subject=excluded.requested_by_subject, execution_slot=excluded.execution_slot,
			updated_at=excluded.updated_at, completed_at=excluded.completed_at`,
		req.ID, req.Revision, req.AttemptToken, req.FleetPoolID, nullableString(req.ProjectID), req.Status, req.DesiredCount,
		req.ExecutionTargetID, req.ProviderOperationID, req.IdempotencyKey, req.ObservedCount, req.ReadyCount,
		req.PendingCount, req.DrainingCount, req.FailedCount, req.DeadlineAt, req.LastError, req.Reason,
		req.RequestedBySubject, req.ExecutionSlot, req.CreatedAt, req.UpdatedAt, req.CompletedAt); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) CreateProvisioningRequestIfAbsent(req *ProvisioningRequest) (bool, error) {
	_, created, err := s.createProvisioningRequestIfAbsentInternal(context.Background(), "", "", 0, req, false)
	return created, err
}

// CreateProvisioningRequestIfAbsentIfLeaseTermHeld atomically verifies the
// active execution lease term inside the transaction before locking
// fleet_pools and inserting a new provisioning request row.
func (s *SQLiteStore) CreateProvisioningRequestIfAbsentIfLeaseTermHeld(ctx context.Context, leaseName, ownerID string, generation uint64, req *ProvisioningRequest) (bool, bool, error) {
	return s.createProvisioningRequestIfAbsentInternal(ctx, leaseName, ownerID, generation, req, true)
}

func (s *SQLiteStore) createProvisioningRequestIfAbsentInternal(ctx context.Context, leaseName, ownerID string, generation uint64, req *ProvisioningRequest, fenceLease bool) (bool, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if req == nil || strings.TrimSpace(req.ID) == "" {
		return false, false, fmt.Errorf("provisioning request id is required")
	}
	if strings.TrimSpace(req.FleetPoolID) == "" {
		return false, false, fmt.Errorf("provisioning request fleet pool id is required")
	}
	if fenceLease && strings.TrimSpace(leaseName) == "" {
		return false, false, errors.New("execution lease name is required")
	}
	if req.Status == "" {
		req.Status = "pending"
	}
	if req.Revision < 1 {
		req.Revision = 1
	}
	now := time.Now()
	if req.CreatedAt.IsZero() {
		req.CreatedAt = now
	}
	req.UpdatedAt = now
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	if fenceLease {
		held, err := schedulerLeaseTermHeldInTransactionContext(ctx, tx, s.db.dialect, leaseName, strings.TrimSpace(ownerID), generation)
		if err != nil || !held {
			return false, false, err
		}
	}
	// The no-op write is a portable row lock for both SQLite's serialized writer
	// and PostgreSQL. It closes the handler's preflight race with pool suspension
	// or deletion before the durable request becomes visible.
	lockResult, err := tx.ExecContext(ctx, `UPDATE fleet_pools SET updated_at = updated_at WHERE id = ?`, req.FleetPoolID)
	if err != nil {
		return true, false, err
	}
	locked, err := lockResult.RowsAffected()
	if err != nil {
		return true, false, err
	}
	if locked != 1 {
		return true, false, sql.ErrNoRows
	}
	var poolStatus, executionTargetID string
	var poolSlot int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(status, 'active'), COALESCE(execution_target_id, ''), COALESCE(execution_slot, 0) FROM fleet_pools WHERE id = ?`, req.FleetPoolID).Scan(&poolStatus, &executionTargetID, &poolSlot); err != nil {
		return true, false, err
	}
	if status := strings.ToLower(strings.TrimSpace(poolStatus)); status != "" && status != "active" {
		return true, false, ErrFleetPoolNotActive
	}
	if requestTargetID := strings.TrimSpace(req.ExecutionTargetID); requestTargetID != "" && requestTargetID != strings.TrimSpace(executionTargetID) {
		return true, false, ErrFleetPoolPlacementChanged
	}
	if req.ExecutionSlot == 0 {
		req.ExecutionSlot = poolSlot
	} else if req.ExecutionSlot != poolSlot {
		return true, false, ErrFleetPoolPlacementChanged
	}
	// Provider mutations for a pool are serialized. Without this durable guard,
	// two leaders/requests can race UpdateService or an ARM scale patch and one
	// cancellation can roll back the other's successful desired count.
	var activeRequests int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM provisioning_requests
		WHERE fleet_pool_id = ? AND LOWER(TRIM(COALESCE(status, ''))) NOT IN `+provisioningRequestFinishedIn, joinArgs([]any{req.FleetPoolID}, provisioningRequestFinishedArgs)...).Scan(&activeRequests); err != nil {
		return true, false, err
	}
	if activeRequests > 0 {
		return true, false, ErrFleetPoolHasActiveProvisioning
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO provisioning_requests (id, revision, attempt_token, fleet_pool_id, project_id, status, desired_count,
		execution_target_id, execution_slot, provider_operation_id, idempotency_key, observed_count, ready_count, pending_count,
		draining_count, failed_count, deadline_at, last_error, reason, requested_by_subject, created_at, updated_at, completed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`,
		req.ID, req.Revision, req.AttemptToken, req.FleetPoolID, nullableString(req.ProjectID), req.Status, req.DesiredCount,
		req.ExecutionTargetID, req.ExecutionSlot, req.ProviderOperationID, req.IdempotencyKey, req.ObservedCount, req.ReadyCount,
		req.PendingCount, req.DrainingCount, req.FailedCount, req.DeadlineAt, req.LastError, req.Reason,
		req.RequestedBySubject, req.CreatedAt, req.UpdatedAt, req.CompletedAt)
	if err != nil {
		return true, false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return true, false, err
	}
	if affected != 1 {
		return true, false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, true, nil
}

func (s *SQLiteStore) TransitionProvisioningRequest(req *ProvisioningRequest, expectedRevision int, expectedAttemptToken string) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	changed, err := transitionProvisioningRequestWithExecutor(tx, req, expectedRevision, expectedAttemptToken)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return changed, nil
}

// CommitCapacityOperation atomically publishes an attempt's state and, on warm
// success, its desired pool size. An empty lease name is for single-controller
// deployments; HA callers retain the exact launch-time durable term.
func (s *SQLiteStore) CommitCapacityOperation(req *ProvisioningRequest, expectedRevision int, expectedAttemptToken, leaseName, leaseOwnerID string, leaseGeneration uint64, commitWarmSize bool) (bool, error) {
	if commitWarmSize && (req == nil || req.Status != "success") {
		return false, errors.New("warm capacity requires a successful operation")
	}
	var tx *storeTx
	var err error
	var fencedSlot *int
	if leaseName != "" {
		slot, slotErr := resolveFencedExecutionSlot(leaseName)
		if slotErr != nil {
			return false, nil
		}
		fencedSlot = &slot
		tx, err = s.beginExecutionLeaseTermTransaction(leaseName, leaseOwnerID, leaseGeneration)
	} else {
		tx, err = s.db.Begin()
	}
	if err != nil || tx == nil {
		return false, err
	}
	defer tx.Rollback()
	// Lock Rank 4a (fleet_pools) BEFORE Rank 4c (provisioning_requests) to preserve Global Lock Order.
	if commitWarmSize {
		poolQuery := `UPDATE fleet_pools SET desired_size=?, updated_at=? WHERE id=?`
		poolArgs := []any{req.DesiredCount, time.Now(), req.FleetPoolID}
		if fencedSlot != nil {
			poolQuery += ` AND execution_slot=?`
			poolArgs = append(poolArgs, *fencedSlot)
		}
		poolRes, poolErr := tx.Exec(poolQuery, poolArgs...)
		if poolErr != nil {
			return false, poolErr
		}
		poolAffected, poolErr := poolRes.RowsAffected()
		if poolErr != nil {
			return false, poolErr
		}
		if poolAffected != 1 {
			return false, nil
		}
	}
	if fencedSlot != nil {
		var reqSlot int
		if scanErr := tx.QueryRow(`SELECT COALESCE(execution_slot, 0) FROM provisioning_requests WHERE id=?`, req.ID).Scan(&reqSlot); scanErr != nil {
			if errors.Is(scanErr, sql.ErrNoRows) {
				return false, nil
			}
			return false, scanErr
		}
		if reqSlot != *fencedSlot {
			return false, nil
		}
	}
	changed, err := transitionProvisioningRequestWithExecutor(tx, req, expectedRevision, expectedAttemptToken)
	if err != nil {
		return false, err
	}
	if !changed {
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return changed, nil
}

func transitionProvisioningRequestWithExecutor(exec interface {
	Exec(string, ...any) (sql.Result, error)
}, req *ProvisioningRequest, expectedRevision int, expectedAttemptToken string) (bool, error) {
	if req == nil {
		return false, fmt.Errorf("provisioning request is required")
	}
	if req.Revision != expectedRevision+1 {
		return false, fmt.Errorf("provisioning request revision must advance by one")
	}
	req.UpdatedAt = time.Now()
	result, err := exec.Exec(`UPDATE provisioning_requests SET revision=?, attempt_token=?, fleet_pool_id=?, project_id=?, status=?, desired_count=?,
		execution_target_id=?, provider_operation_id=?, idempotency_key=?, observed_count=?, ready_count=?, pending_count=?,
		draining_count=?, failed_count=?, deadline_at=?, last_error=?, reason=?, requested_by_subject=?, updated_at=?, completed_at=?
		WHERE id=? AND COALESCE(revision, 1)=? AND COALESCE(attempt_token, '')=?`,
		req.Revision, req.AttemptToken, req.FleetPoolID, nullableString(req.ProjectID), req.Status, req.DesiredCount,
		req.ExecutionTargetID, req.ProviderOperationID, req.IdempotencyKey, req.ObservedCount, req.ReadyCount,
		req.PendingCount, req.DrainingCount, req.FailedCount, req.DeadlineAt, req.LastError,
		req.Reason, req.RequestedBySubject, req.UpdatedAt, req.CompletedAt,
		req.ID, expectedRevision, expectedAttemptToken)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected == 1, nil
}

// project_id is NULL for a project-less request (WP4.1: never empty); the
// Go value spells that as "".
const provisioningRequestSelect = `SELECT id, COALESCE(revision, 1), COALESCE(attempt_token, ''), fleet_pool_id, COALESCE(project_id, ''), COALESCE(status, 'pending'),
	desired_count, COALESCE(execution_target_id, ''), COALESCE(execution_slot, 0), COALESCE(provider_operation_id, ''), COALESCE(idempotency_key, ''),
	COALESCE(observed_count, 0), COALESCE(ready_count, 0), COALESCE(pending_count, 0), COALESCE(draining_count, 0),
	COALESCE(failed_count, 0), deadline_at, COALESCE(last_error, ''), COALESCE(reason, ''),
	COALESCE(requested_by_subject, ''), created_at, updated_at, completed_at
	FROM provisioning_requests`

func scanProvisioningRequest(row capacityRowScanner) (*ProvisioningRequest, error) {
	var req ProvisioningRequest
	if err := row.Scan(&req.ID, &req.Revision, &req.AttemptToken, &req.FleetPoolID, &req.ProjectID, &req.Status, &req.DesiredCount,
		&req.ExecutionTargetID, &req.ExecutionSlot, &req.ProviderOperationID, &req.IdempotencyKey, &req.ObservedCount, &req.ReadyCount,
		&req.PendingCount, &req.DrainingCount, &req.FailedCount, &req.DeadlineAt, &req.LastError,
		&req.Reason, &req.RequestedBySubject, &req.CreatedAt, &req.UpdatedAt, &req.CompletedAt); err != nil {
		return nil, err
	}
	return &req, nil
}

func (s *SQLiteStore) GetProvisioningRequest(id string) (*ProvisioningRequest, error) {
	req, err := scanProvisioningRequest(s.db.QueryRow(provisioningRequestSelect+` WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	events, err := s.ListProvisioningEvents(id)
	if err != nil {
		return nil, err
	}
	req.Events = events
	return req, nil
}

func (s *SQLiteStore) ListProvisioningRequests(fleetPoolID string, limit int, offset int) ([]*ProvisioningRequest, error) {
	query := provisioningRequestSelect
	args := []any{}
	if fleetPoolID != "" {
		query += ` WHERE fleet_pool_id = ?`
		args = append(args, fleetPoolID)
	}
	query += ` ORDER BY created_at DESC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
		if offset > 0 {
			query += ` OFFSET ?`
			args = append(args, offset)
		}
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]*ProvisioningRequest, 0)
	for rows.Next() {
		req, err := scanProvisioningRequest(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, req)
	}
	return items, rows.Err()
}

func (s *SQLiteStore) SaveProvisioningEvent(event *ProvisioningEvent) error {
	if event == nil {
		return fmt.Errorf("provisioning event is required")
	}
	if event.Timestamp.IsZero() {
		event.Timestamp = time.Now()
	}
	_, err := s.db.Exec(`INSERT INTO provisioning_events (id, request_id, event_type, message, timestamp)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET event_type=excluded.event_type, message=excluded.message`,
		event.ID, event.RequestID, event.EventType, event.Message, event.Timestamp)
	return err
}

func (s *SQLiteStore) ListProvisioningEvents(requestID string) ([]*ProvisioningEvent, error) {
	rows, err := s.db.Query(`SELECT id, request_id, event_type, COALESCE(message, ''), timestamp
		FROM provisioning_events WHERE request_id = ? ORDER BY timestamp ASC`, requestID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := make([]*ProvisioningEvent, 0)
	for rows.Next() {
		var e ProvisioningEvent
		if err := rows.Scan(&e.ID, &e.RequestID, &e.EventType, &e.Message, &e.Timestamp); err != nil {
			return nil, err
		}
		events = append(events, &e)
	}
	return events, rows.Err()
}

// ---- fleet alert acknowledgements ----------------------------------------

func (s *SQLiteStore) SaveFleetAlertAck(ack *FleetAlertAck) error {
	if ack == nil {
		return fmt.Errorf("fleet alert acknowledgement is required")
	}
	if ack.ID == "" {
		return fmt.Errorf("fleet alert acknowledgement id is required")
	}
	now := time.Now()
	if ack.AcknowledgedAt.IsZero() {
		ack.AcknowledgedAt = now
	}
	ack.UpdatedAt = now
	_, err := s.db.Exec(`INSERT INTO fleet_alert_acks (
			id, alert_type, target, region, severity, summary, note,
			acknowledged_by_subject, acknowledged_by_display_name, acknowledged_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			alert_type=excluded.alert_type, target=excluded.target, region=excluded.region,
			severity=excluded.severity, summary=excluded.summary, note=excluded.note,
			acknowledged_by_subject=excluded.acknowledged_by_subject,
			acknowledged_by_display_name=excluded.acknowledged_by_display_name,
			acknowledged_at=excluded.acknowledged_at, updated_at=excluded.updated_at`,
		ack.ID, ack.AlertType, ack.Target, ack.Region, ack.Severity, ack.Summary, ack.Note,
		ack.AcknowledgedBySubject, ack.AcknowledgedByDisplayName, ack.AcknowledgedAt, ack.UpdatedAt)
	return err
}

func (s *SQLiteStore) DeleteFleetAlertAck(id string) error {
	_, err := s.db.Exec(`DELETE FROM fleet_alert_acks WHERE id = ?`, id)
	return err
}

func (s *SQLiteStore) ListFleetAlertAcks() ([]*FleetAlertAck, error) {
	rows, err := s.db.Query(`SELECT id, alert_type, target, COALESCE(region, ''), COALESCE(severity, ''),
			COALESCE(summary, ''), COALESCE(note, ''), COALESCE(acknowledged_by_subject, ''),
			COALESCE(acknowledged_by_display_name, ''), acknowledged_at, updated_at
		FROM fleet_alert_acks ORDER BY acknowledged_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	acks := make([]*FleetAlertAck, 0)
	for rows.Next() {
		var ack FleetAlertAck
		if err := rows.Scan(&ack.ID, &ack.AlertType, &ack.Target, &ack.Region, &ack.Severity, &ack.Summary, &ack.Note,
			&ack.AcknowledgedBySubject, &ack.AcknowledgedByDisplayName, &ack.AcknowledgedAt, &ack.UpdatedAt); err != nil {
			return nil, err
		}
		acks = append(acks, &ack)
	}
	return acks, rows.Err()
}

var (
	ErrFleetPoolRebindTargetSlotActive         = errors.New("target controller slot currently holds an active lease")
	ErrFleetPoolRebindPoolBusy                 = errors.New("fleet pool or target slot has active runs or capacity operations")
	ErrFleetPoolRebindLiveTablesRequirePrimary = errors.New("fleet pool cannot leave slot 0 while referenced by a project with live tables")
	ErrCrossSlotGeneratorTargetOverlap         = errors.New("generator target is already bound to another execution slot")
)

func staticTargetsFromExecutionTargetSpecJSON(specJSON string) []string {
	var env executionTargetSpecEnvelope
	if err := json.Unmarshal([]byte(specJSON), &env); err == nil && env.Static != nil && len(env.Static.Targets) > 0 {
		return env.Static.Targets
	}
	var direct StaticExecutionTargetSpec
	if err := json.Unmarshal([]byte(specJSON), &direct); err == nil && len(direct.Targets) > 0 {
		return direct.Targets
	}
	return nil
}

func canonicalStorageGeneratorTargetKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	addr := strings.TrimSpace(strings.SplitN(trimmed, "|", 2)[0])
	if addr == "" {
		return ""
	}
	lower := strings.ToLower(addr)
	if strings.HasPrefix(lower, "reverse://") {
		return ""
	}
	const dnsPrefix = "dns://"
	if strings.HasPrefix(lower, dnsPrefix) {
		rest := addr[len(dnsPrefix):]
		host, port, err := net.SplitHostPort(rest)
		if err == nil && host != "" && port != "" {
			return dnsPrefix + net.JoinHostPort(strings.ToLower(strings.TrimSuffix(host, ".")), port)
		}
		return lower
	}
	host, port, err := net.SplitHostPort(addr)
	if err == nil && host != "" && port != "" {
		return net.JoinHostPort(strings.ToLower(host), port)
	}
	return lower
}

func queryFleetPoolStaticTargetsTx(ctx context.Context, tx *storeTx, poolID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT COALESCE(m.target, ''), COALESCE(g.target, '')
		FROM fleet_pool_members m
		LEFT JOIN generator_metadata g ON g.generator_id = m.generator_id
		WHERE m.pool_id = ?`, strings.TrimSpace(poolID))
	if err != nil {
		return nil, err
	}
	var out []string
	for rows.Next() {
		var memberAddr, metaAddr string
		if scanErr := rows.Scan(&memberAddr, &metaAddr); scanErr != nil {
			_ = rows.Close()
			return nil, scanErr
		}
		for _, addr := range []string{memberAddr, metaAddr} {
			if key := canonicalStorageGeneratorTargetKey(addr); key != "" {
				out = append(out, addr)
			}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return out, nil
}

func advisoryLockStaticTargetsTx(ctx context.Context, tx *storeTx, dialect storeDialect, wanted map[string]string) error {
	if dialect != storeDialectPostgres || len(wanted) == 0 {
		return nil
	}
	keys := make([]string, 0, len(wanted))
	for key := range wanted {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		h := fnv.New64a()
		_, _ = h.Write([]byte("apexload_static_target:" + key))
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(?)`, int64(h.Sum64())); err != nil {
			return err
		}
	}
	return nil
}

func validateCrossSlotStaticTargetsTx(ctx context.Context, tx *storeTx, dialect storeDialect, targetSlot int, excludePoolID, excludeTargetID string, candidateAddrs []string) error {
	if len(candidateAddrs) == 0 {
		return nil
	}
	wanted := make(map[string]string, len(candidateAddrs))
	for _, raw := range candidateAddrs {
		if key := canonicalStorageGeneratorTargetKey(raw); key != "" {
			wanted[key] = strings.TrimSpace(raw)
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	if err := advisoryLockStaticTargetsTx(ctx, tx, dialect, wanted); err != nil {
		return err
	}

	// Check pool members on other execution slots (both member.target and metadata.target).
	memberQuery := `SELECT p.id, COALESCE(p.execution_slot, 0), COALESCE(m.target, ''), COALESCE(g.target, '')
		FROM fleet_pools p
		JOIN fleet_pool_members m ON m.pool_id = p.id
		LEFT JOIN generator_metadata g ON g.generator_id = m.generator_id
		WHERE p.id <> ? AND COALESCE(p.execution_slot, 0) <> ?`
	rows, err := tx.QueryContext(ctx, memberQuery, strings.TrimSpace(excludePoolID), targetSlot)
	if err != nil {
		return err
	}
	for rows.Next() {
		var pid, mAddr, gAddr string
		var slot int
		if scanErr := rows.Scan(&pid, &slot, &mAddr, &gAddr); scanErr != nil {
			_ = rows.Close()
			return scanErr
		}
		for _, addr := range []string{mAddr, gAddr} {
			if key := canonicalStorageGeneratorTargetKey(addr); key != "" {
				if raw, overlap := wanted[key]; overlap {
					_ = rows.Close()
					return fmt.Errorf("%w: %q is already bound to fleet pool %q on slot %d", ErrCrossSlotGeneratorTargetOverlap, raw, pid, slot)
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	// Check generator_metadata pool bindings on other slots.
	metaQuery := `SELECT p.id, COALESCE(p.execution_slot, 0), COALESCE(g.target, '')
		FROM generator_metadata g
		JOIN fleet_pools p ON p.id = g.fleet_pool_id
		WHERE p.id <> ? AND COALESCE(p.execution_slot, 0) <> ?`
	rows, err = tx.QueryContext(ctx, metaQuery, strings.TrimSpace(excludePoolID), targetSlot)
	if err != nil {
		return err
	}
	for rows.Next() {
		var pid, addr string
		var slot int
		if scanErr := rows.Scan(&pid, &slot, &addr); scanErr != nil {
			_ = rows.Close()
			return scanErr
		}
		if key := canonicalStorageGeneratorTargetKey(addr); key != "" {
			if raw, overlap := wanted[key]; overlap {
				_ = rows.Close()
				return fmt.Errorf("%w: %q is already bound to fleet pool %q on slot %d", ErrCrossSlotGeneratorTargetOverlap, raw, pid, slot)
			}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	// Check enabled static execution targets on other slots.
	etQuery := `SELECT id, COALESCE(execution_slot, 0), COALESCE(status, ''), COALESCE(spec_json, '{}')
		FROM execution_targets
		WHERE id <> ? AND COALESCE(execution_slot, 0) <> ? AND LOWER(TRIM(COALESCE(kind, ''))) = 'static'`
	rows, err = tx.QueryContext(ctx, etQuery, strings.TrimSpace(excludeTargetID), targetSlot)
	if err != nil {
		return err
	}
	for rows.Next() {
		var etID, status, specJSON string
		var slot int
		if scanErr := rows.Scan(&etID, &slot, &status, &specJSON); scanErr != nil {
			_ = rows.Close()
			return scanErr
		}
		if strings.EqualFold(strings.TrimSpace(status), "disabled") {
			continue
		}
		for _, addr := range staticTargetsFromExecutionTargetSpecJSON(specJSON) {
			if key := canonicalStorageGeneratorTargetKey(addr); key != "" {
				if raw, overlap := wanted[key]; overlap {
					_ = rows.Close()
					return fmt.Errorf("%w: %q is already bound to execution target %q on slot %d", ErrCrossSlotGeneratorTargetOverlap, raw, etID, slot)
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	return rows.Close()
}

// RebindIdleFleetPoolSlotIfLeaseHeld atomically rebinds an idle fleet pool
// (and any exclusively owned execution_target) to targetSlot under Primary
// leadership while obeying the Global Rank Order 1 -> 2 -> 4 -> 7.
func (s *SQLiteStore) RebindIdleFleetPoolSlotIfLeaseHeld(ctx context.Context, poolID string, targetSlot int, hasProjectLiveTables func(projectID string) (bool, error), primaryOwnerID string, primaryGeneration uint64) (bool, error) {
	held, _, err := s.rebindIdleFleetPoolSlotInternal(ctx, poolID, targetSlot, nil, nil, false, time.Time{}, hasProjectLiveTables, primaryOwnerID, primaryGeneration)
	return held, err
}

// UpdateFleetPoolAndRebindSlotIfLeaseHeld atomically validates optimistic
// concurrency, rebinds an idle fleet pool (and any exclusively owned idle
// execution_target) to targetSlot, applies pool field/member updates, and
// fast-forwards the target slot lease generation in a single Primary-fenced TX.
func (s *SQLiteStore) UpdateFleetPoolAndRebindSlotIfLeaseHeld(ctx context.Context, targetSlot int, pool *FleetPool, members []*FleetPoolMember, replaceMembers bool, expectedUpdatedAt time.Time, hasProjectLiveTables func(projectID string) (bool, error), primaryOwnerID string, primaryGeneration uint64) (bool, bool, error) {
	if pool == nil || strings.TrimSpace(pool.ID) == "" || expectedUpdatedAt.IsZero() {
		return false, false, errors.New("fleet pool id and expected updated_at are required")
	}
	return s.rebindIdleFleetPoolSlotInternal(ctx, pool.ID, targetSlot, pool, members, replaceMembers, expectedUpdatedAt, hasProjectLiveTables, primaryOwnerID, primaryGeneration)
}

func (s *SQLiteStore) rebindIdleFleetPoolSlotInternal(ctx context.Context, poolID string, targetSlot int, poolUpdate *FleetPool, members []*FleetPoolMember, replaceMembers bool, expectedUpdatedAt time.Time, hasProjectLiveTables func(projectID string) (bool, error), primaryOwnerID string, primaryGeneration uint64) (leaseHeld bool, updated bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	poolID = strings.TrimSpace(poolID)
	primaryOwnerID = strings.TrimSpace(primaryOwnerID)
	if poolID == "" || targetSlot < 0 || primaryOwnerID == "" || primaryGeneration == 0 {
		return false, false, errors.New("pool_id, non-negative target_slot, and primary lease term are required")
	}
	var targetLeaseName string
	if targetSlot >= 1 {
		var lErr error
		targetLeaseName, lErr = ExecutionLeaseNameForSlot(targetSlot)
		if lErr != nil || targetLeaseName == "" {
			return false, false, fmt.Errorf("invalid target execution slot %d", targetSlot)
		}
	}

	var preOldSlot int
	if scanErr := s.db.QueryRowContext(ctx, `SELECT COALESCE(execution_slot, 0) FROM fleet_pools WHERE id = ?`, poolID).Scan(&preOldSlot); scanErr != nil && !errors.Is(scanErr, sql.ErrNoRows) {
		return false, false, scanErr
	}
	if err := ensureWorkerSlotLeasesExistBeforeTx(ctx, s.db, []int{preOldSlot, targetSlot}); err != nil {
		return false, false, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()

	// Rank 1 -> Rank 2: Lock source and target worker slot leases in ascending
	// order BEFORE verifying Primary slot-0 execution lease ownership.
	held, prep, err := prepareWorkerSlotAndPrimaryLeasesTx(ctx, tx, s.db.dialect, []int{preOldSlot, targetSlot}, primaryOwnerID, primaryGeneration, true)
	if err != nil || !held {
		return false, false, err
	}
	now := prep.now

	// Rank 4: Lock fleet_pools and validate execution_target slot affinity.
	poolQuery := `SELECT execution_slot, COALESCE(execution_target_id, ''), updated_at, CAST(updated_at AS TEXT) FROM fleet_pools WHERE id = ?`
	if s.db.dialect == storeDialectPostgres {
		poolQuery += ` FOR UPDATE`
	}
	var (
		oldSlot           int
		oldTargetID       string
		currentUpdatedAt  time.Time
		currentUpdatedRaw string
	)
	if err := tx.QueryRowContext(ctx, poolQuery, poolID).Scan(&oldSlot, &oldTargetID, &currentUpdatedAt, &currentUpdatedRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if poolUpdate != nil {
				return true, false, nil
			}
			return true, false, sql.ErrNoRows
		}
		return false, false, err
	}
	if oldSlot != preOldSlot {
		if poolUpdate == nil {
			return true, false, fmt.Errorf("%w: pool %q slot changed concurrently", ErrFleetPoolPlacementChanged, poolID)
		}
		return true, false, nil
	}
	if poolUpdate != nil && !currentUpdatedAt.Equal(expectedUpdatedAt) {
		return true, false, nil
	}

	oldTargetID = strings.TrimSpace(oldTargetID)
	nextTargetID := oldTargetID
	if poolUpdate != nil {
		nextTargetID = strings.TrimSpace(poolUpdate.ExecutionTargetID)
	}
	if poolUpdate != nil && nextTargetID != oldTargetID {
		if err := requireFleetPoolCapacityReleasedTx(tx, poolID); err != nil {
			return true, false, err
		}
	}

	moveTargetID := ""
	if nextTargetID != "" {
		etQuery := `SELECT COALESCE(execution_slot, 0) FROM execution_targets WHERE id = ?`
		if s.db.dialect == storeDialectPostgres {
			etQuery += ` FOR UPDATE`
		}
		var etSlot int
		if err := tx.QueryRowContext(ctx, etQuery, nextTargetID).Scan(&etSlot); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return true, false, errors.New("execution target does not exist")
			}
			return false, false, err
		}
		if poolUpdate != nil && nextTargetID != oldTargetID {
			if etSlot != targetSlot {
				return true, false, fmt.Errorf("%w: execution target %q belongs to execution slot %d, not slot %d", ErrFleetPoolRebindPoolBusy, nextTargetID, etSlot, targetSlot)
			}
		} else if etSlot != targetSlot {
			var sharedCount int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM fleet_pools WHERE execution_target_id = ? AND id <> ?`, nextTargetID, poolID).Scan(&sharedCount); err != nil {
				return false, false, err
			}
			if sharedCount > 0 {
				return true, false, fmt.Errorf("%w: execution target %q is shared by %d other fleet pool(s) and cannot move to slot %d", ErrFleetPoolRebindPoolBusy, nextTargetID, sharedCount, targetSlot)
			}
			var busyTargetIntent bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM capacity_instance_intents WHERE execution_target_id = ? AND state <> ?)`, nextTargetID, CapacityIntentTerminated).Scan(&busyTargetIntent); err != nil {
				return false, false, err
			}
			if busyTargetIntent {
				return true, false, fmt.Errorf("%w: execution target %q has active capacity intents and cannot move to slot %d", ErrFleetPoolRebindPoolBusy, nextTargetID, targetSlot)
			}
			moveTargetID = nextTargetID
		}
	}
	_ = targetLeaseName

	// Check active provisioning_requests and non-terminated capacity_instance_intents for poolID (and targetSlot).
	reqQuery := `SELECT EXISTS (SELECT 1 FROM provisioning_requests WHERE (fleet_pool_id = ?`
	reqArgs := []any{poolID}
	if targetSlot >= 1 {
		reqQuery += ` OR execution_slot = ?`
		reqArgs = append(reqArgs, targetSlot)
	}
	reqQuery += `) AND LOWER(TRIM(COALESCE(status, ''))) NOT IN ` + provisioningRequestFinishedIn + `)`
	var busy bool
	if err := tx.QueryRowContext(ctx, reqQuery, joinArgs(reqArgs, provisioningRequestFinishedArgs)...).Scan(&busy); err != nil {
		return false, false, err
	}
	if busy {
		return true, false, fmt.Errorf("%w: active provisioning requests exist", ErrFleetPoolRebindPoolBusy)
	}

	intentQuery := `SELECT EXISTS (SELECT 1 FROM capacity_instance_intents WHERE (fleet_pool_id = ?`
	intentArgs := []any{poolID}
	if targetSlot >= 1 {
		intentQuery += ` OR execution_slot = ?`
		intentArgs = append(intentArgs, targetSlot)
	}
	intentQuery += `) AND state <> ?)`
	intentArgs = append(intentArgs, CapacityIntentTerminated)
	if err := tx.QueryRowContext(ctx, intentQuery, intentArgs...).Scan(&busy); err != nil {
		return false, false, err
	}
	if busy {
		return true, false, fmt.Errorf("%w: non-terminated capacity intents exist", ErrFleetPoolRebindPoolBusy)
	}

	// Rank 7: Lock candidate non-terminal / in-window tests and inspect pool assignment / preparations / pod reservations / Q4.
	// Only runs on the source and target slots, and unbound runs (which may
	// be assigned to this pool), are read and locked: runs bound to any other
	// slot are irrelevant to the move, and locking them would make a rebind
	// between two idle slots wait on (and hold lease locks against) busy ones.
	testsQuery := `SELECT id, project_id, COALESCE(status, ''), COALESCE(execution_slot, 0), COALESCE(placement_state, 'unbound'), COALESCE(grant_slot, 0), COALESCE(assignment_json, '')
		FROM tests
		WHERE (status IS NULL OR status NOT IN ` + terminalRunStatusIn + ` OR COALESCE(placement_state, 'unbound') = 'in_window')
			AND ` + rebindInvolvedTestsPredicate + `
		ORDER BY id`
	if s.db.dialect == storeDialectPostgres {
		testsQuery += ` FOR UPDATE`
	}
	testRows, err := tx.QueryContext(ctx, testsQuery, joinArgs(terminalRunStatusArgs, rebindInvolvedTestsArgs(oldSlot, targetSlot, true))...)
	if err != nil {
		return false, false, err
	}
	type candidateTest struct {
		id             string
		projectID      string
		status         string
		execSlot       int
		placementState string
		grantSlot      int
		assignPoolID   string
	}
	var candidates []candidateTest
	for testRows.Next() {
		var (
			c          candidateTest
			assignJSON string
		)
		if err := testRows.Scan(&c.id, &c.projectID, &c.status, &c.execSlot, &c.placementState, &c.grantSlot, &assignJSON); err != nil {
			_ = testRows.Close()
			return false, false, err
		}
		if strings.TrimSpace(assignJSON) != "" && strings.TrimSpace(assignJSON) != "null" {
			var assign struct {
				PoolID string `json:"pool_id"`
			}
			_ = json.Unmarshal([]byte(assignJSON), &assign)
			c.assignPoolID = strings.TrimSpace(assign.PoolID)
		}
		candidates = append(candidates, c)
	}
	if err := testRows.Err(); err != nil {
		_ = testRows.Close()
		return false, false, err
	}
	if err := testRows.Close(); err != nil {
		return false, false, err
	}

	for _, c := range candidates {
		isTargetSlotBusy := targetSlot >= 1 && ((c.execSlot == targetSlot && (c.placementState == "bound_idle" || c.placementState == "granted" || c.placementState == "in_window")) ||
			(c.grantSlot == targetSlot && c.placementState == "granted"))
		if isTargetSlotBusy {
			return true, false, fmt.Errorf("%w: target slot %d holds test %q", ErrFleetPoolRebindPoolBusy, targetSlot, c.id)
		}
		// SO-41: An unpooled active/bound/granted/in-window run on oldSlot uses every
		// configured target on oldSlot, so rebinding any pool away from oldSlot must wait.
		if targetSlot != oldSlot && c.assignPoolID == "" && rebindTestUsesUnpooledSlot(c.status, c.placementState, c.execSlot, c.grantSlot, oldSlot) {
			return true, false, fmt.Errorf("%w: unpooled test %q uses slot %d", ErrFleetPoolRebindPoolBusy, c.id, oldSlot)
		}
		if c.assignPoolID == poolID || (targetSlot != oldSlot && c.assignPoolID == "" && c.execSlot == oldSlot && (c.placementState != "granted" || c.grantSlot == oldSlot)) {
			if c.assignPoolID == poolID && (c.placementState == "bound_idle" || c.placementState == "granted" || c.placementState == "in_window") {
				return true, false, fmt.Errorf("%w: test %q on pool %q has placement_state %q", ErrFleetPoolRebindPoolBusy, c.id, poolID, c.placementState)
			}
			var hasPrepOrPod bool
			if err := tx.QueryRowContext(ctx, `SELECT CASE WHEN
				EXISTS (SELECT 1 FROM preparations WHERE test_id = ? AND state IN `+preparationOpenIn+`)
				OR EXISTS (SELECT 1 FROM pod_capacity_reservations WHERE test_id = ? AND LOWER(TRIM(COALESCE(state, ''))) <> 'released')
				THEN 1 ELSE 0 END`, joinArgs([]any{c.id}, preparationOpenArgs, []any{c.id})...).Scan(&hasPrepOrPod); err != nil {
				return false, false, err
			}
			if hasPrepOrPod {
				if c.assignPoolID == poolID {
					return true, false, fmt.Errorf("%w: test %q on pool %q has active preparation or pod reservation", ErrFleetPoolRebindPoolBusy, c.id, poolID)
				}
				return true, false, fmt.Errorf("%w: unpooled test %q on slot %d has active preparation or pod reservation", ErrFleetPoolRebindPoolBusy, c.id, oldSlot)
			}
			if c.assignPoolID == poolID && targetSlot != 0 {
				var dbHasLive bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM project_live_tables WHERE project_id = ?)`, normalizeProjectID(c.projectID)).Scan(&dbHasLive); err != nil {
					return false, false, err
				}
				if dbHasLive {
					return true, false, fmt.Errorf("%w: project %q has live tables for test %q", ErrFleetPoolRebindLiveTablesRequirePrimary, c.projectID, c.id)
				}
				if hasProjectLiveTables != nil {
					hasLive, err := hasProjectLiveTables(normalizeProjectID(c.projectID))
					if err != nil {
						return false, false, err
					}
					if hasLive {
						return true, false, fmt.Errorf("%w: project %q has live tables for test %q", ErrFleetPoolRebindLiveTablesRequirePrimary, c.projectID, c.id)
					}
				}
			}
		}
	}

	// Target slot cannot retain open preparations or pod reservations even on other pools.
	if targetSlot >= 1 {
		var targetChildBusy bool
		if err := tx.QueryRowContext(ctx, `SELECT CASE WHEN
			EXISTS (SELECT 1 FROM preparations p JOIN tests t ON t.id = p.test_id WHERE t.execution_slot = ? AND p.state IN `+preparationOpenIn+`)
			OR EXISTS (SELECT 1 FROM pod_capacity_reservations r JOIN tests t ON t.id = r.test_id WHERE t.execution_slot = ? AND LOWER(TRIM(COALESCE(r.state, ''))) <> 'released')
			THEN 1 ELSE 0 END`, joinArgs([]any{targetSlot}, preparationOpenArgs, []any{targetSlot})...).Scan(&targetChildBusy); err != nil {
			return false, false, err
		}
		if targetChildBusy {
			return true, false, fmt.Errorf("%w: target slot %d has active preparations or pod reservations", ErrFleetPoolRebindPoolBusy, targetSlot)
		}
	}

	if poolUpdate != nil {
		poolUpdate.ExecutionSlot = targetSlot
		poolUpdate.UpdatedAt = localVersionTimestamp()
		normalizeFleetPoolPlacementDefaults(poolUpdate)
		res, err := tx.ExecContext(ctx, `UPDATE fleet_pools SET name = ?, description = ?, cloud_provider = ?, region = ?, min_size = ?, max_size = ?, desired_size = ?, status = ?, tags_json = ?, cluster_id = ?, execution_target_id = ?, execution_slot = ?, allocation_json = ?, domain_id = ?, lifecycle_mode = ?, warm_floor = ?, readiness_timeout_seconds = ?, idle_grace_seconds = ?, runtime_profile_id = ?, capacity_admission = ?, updated_at = ?
			WHERE id = ? AND CAST(updated_at AS TEXT) = ?`,
			poolUpdate.Name, poolUpdate.Description, poolUpdate.CloudProvider, poolUpdate.Region, poolUpdate.MinSize, poolUpdate.MaxSize,
			poolUpdate.DesiredSize, poolUpdate.Status, marshalTags(poolUpdate.Tags), poolUpdate.ClusterID, poolUpdate.ExecutionTargetID,
			poolUpdate.ExecutionSlot, marshalAllocation(poolUpdate.Allocation), poolUpdate.DomainID, poolUpdate.LifecycleMode, poolUpdate.WarmFloor,
			poolUpdate.ReadinessTimeoutSeconds, poolUpdate.IdleGraceSeconds, poolUpdate.RuntimeProfileID, poolUpdate.CapacityAdmission,
			poolUpdate.UpdatedAt, poolUpdate.ID, currentUpdatedRaw)
		if err != nil {
			return true, false, err
		}
		affected, err := res.RowsAffected()
		if err != nil || affected != 1 {
			return true, false, err
		}
		if replaceMembers {
			if err := replaceFleetPoolMembersTx(tx, poolUpdate.ID, members); err != nil {
				return true, false, err
			}
		}
	} else {
		if _, err := tx.ExecContext(ctx, `UPDATE fleet_pools SET execution_slot = ?, updated_at = ? WHERE id = ?`, targetSlot, now, poolID); err != nil {
			return false, false, err
		}
	}
	if targetSlot != oldSlot {
		candidateStaticAddrs, addrErr := queryFleetPoolStaticTargetsTx(ctx, tx, poolID)
		if addrErr != nil {
			return false, false, addrErr
		}
		if moveTargetID != "" {
			var kind, status, specJSON string
			if scanErr := tx.QueryRowContext(ctx, `SELECT COALESCE(kind, ''), COALESCE(status, ''), COALESCE(spec_json, '{}') FROM execution_targets WHERE id = ?`, moveTargetID).Scan(&kind, &status, &specJSON); scanErr == nil {
				if strings.EqualFold(strings.TrimSpace(kind), ExecutionTargetStatic) && !strings.EqualFold(strings.TrimSpace(status), "disabled") {
					candidateStaticAddrs = append(candidateStaticAddrs, staticTargetsFromExecutionTargetSpecJSON(specJSON)...)
				}
			}
		}
		if err := validateCrossSlotStaticTargetsTx(ctx, tx, s.db.dialect, targetSlot, poolID, moveTargetID, candidateStaticAddrs); err != nil {
			return true, false, err
		}
	}
	if moveTargetID != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE execution_targets SET execution_slot = ?, updated_at = ? WHERE id = ?`, targetSlot, now, moveTargetID); err != nil {
			return false, false, err
		}
	}
	if oldSlot >= 1 && oldSlot != targetSlot {
		if err := advanceWorkerSlotLeaseGenerationWithModeTx(ctx, tx, s.db.dialect, prep, oldSlot, false, false); err != nil {
			return true, false, err
		}
	}
	if targetSlot != oldSlot {
		if err := advanceWorkerSlotLeaseGenerationWithModeTx(ctx, tx, s.db.dialect, prep, targetSlot, false, true); err != nil {
			return true, false, err
		}
	} else if targetSlot >= 1 {
		if err := advanceWorkerSlotLeaseGenerationWithModeTx(ctx, tx, s.db.dialect, prep, targetSlot, false, true); err != nil {
			return true, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, true, nil
}

// rebindInvolvedTestsPredicate selects the runs a pool rebind or execution
// target slot change must inspect: bound to the source or target slot, granted
// to either, or (pool rebinds only) unbound. Arguments: rebindInvolvedTestsArgs.
const rebindInvolvedTestsPredicate = `(COALESCE(execution_slot, 0) IN (?, ?)
	OR (COALESCE(placement_state, 'unbound') = 'granted' AND COALESCE(grant_slot, 0) IN (?, ?))
	OR (? = 1 AND COALESCE(placement_state, 'unbound') = 'unbound'))`

func rebindInvolvedTestsArgs(oldSlot, targetSlot int, includeUnbound bool) []any {
	unbound := 0
	if includeUnbound {
		unbound = 1
	}
	return []any{oldSlot, targetSlot, oldSlot, targetSlot, unbound}
}

func rebindTestUsesUnpooledSlot(status, placementState string, execSlot, grantSlot, oldSlot int) bool {
	upper := strings.ToUpper(strings.TrimSpace(status))
	isTerminal := upper == "COMPLETE" || upper == "COMPLETED" || upper == "FAILED" || upper == "STOPPED" || upper == "CANCELLED" || upper == "ABORTED"
	if placementState == "granted" {
		return grantSlot == oldSlot || (grantSlot <= 0 && execSlot == oldSlot)
	}
	if execSlot != oldSlot {
		return false
	}
	if placementState == "bound_idle" || placementState == "in_window" {
		return true
	}
	return !isTerminal && upper != "" && upper != "PENDING" && upper != "QUEUED" && upper != "DRAFT"
}
