package storage

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

var (
	_ CapacityInstanceIntentStore = (*SQLiteStore)(nil)
	_ CapacityInstanceIntentStore = (*PostgresStore)(nil)
)

const capacityInstanceIntentSelect = `SELECT id, execution_target_id, fleet_pool_id, COALESCE(execution_slot, 0),
	COALESCE(test_id, ''), COALESCE(provisioning_request_id, ''), client_token, launch_nonce,
	COALESCE(generator_id, ''), COALESCE(provider_id, ''), state, archive_state, cleanup_deadline, created_at, updated_at
	FROM capacity_instance_intents`

func scanCapacityInstanceIntent(row capacityRowScanner) (*CapacityInstanceIntent, error) {
	var intent CapacityInstanceIntent
	if err := row.Scan(&intent.ID, &intent.ExecutionTargetID, &intent.FleetPoolID, &intent.ExecutionSlot, &intent.TestID,
		&intent.ProvisioningRequestID, &intent.ClientToken, &intent.LaunchNonce, &intent.GeneratorID, &intent.ProviderID,
		&intent.State, &intent.ArchiveState, &intent.CleanupDeadline, &intent.CreatedAt, &intent.UpdatedAt); err != nil {
		return nil, err
	}
	return &intent, nil
}

func (s *SQLiteStore) CreateCapacityInstanceIntent(intent *CapacityInstanceIntent) error {
	if intent == nil || strings.TrimSpace(intent.ID) == "" || strings.TrimSpace(intent.ExecutionTargetID) == "" ||
		strings.TrimSpace(intent.FleetPoolID) == "" || strings.TrimSpace(intent.ClientToken) == "" ||
		strings.TrimSpace(intent.LaunchNonce) == "" || strings.TrimSpace(intent.GeneratorID) == "" {
		return errors.New("capacity instance intent identity, target, pool, client token, launch nonce, and generator id are required")
	}
	if intent.State == "" {
		intent.State = CapacityIntentPlanned
	}
	if intent.ArchiveState == "" {
		intent.ArchiveState = CapacityArchivePending
	}
	now := time.Now().UTC()
	if intent.CreatedAt.IsZero() {
		intent.CreatedAt = now
	}
	intent.UpdatedAt = now
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	claimed, err := claimReverseGeneratorIdentityTx(tx, strings.TrimSpace(intent.ExecutionTargetID), strings.TrimSpace(intent.GeneratorID))
	if err != nil {
		return err
	}
	if !claimed {
		return errors.New("capacity generator identity belongs to another execution target")
	}
	_, err = tx.Exec(`INSERT INTO capacity_instance_intents
		(id, execution_target_id, fleet_pool_id, execution_slot, test_id, provisioning_request_id, client_token,
		 launch_nonce, generator_id, provider_id, state, archive_state, cleanup_deadline, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, intent.ID, intent.ExecutionTargetID,
		intent.FleetPoolID, intent.ExecutionSlot, nullableString(intent.TestID), nullableString(intent.ProvisioningRequestID),
		intent.ClientToken, intent.LaunchNonce, intent.GeneratorID, nullableString(intent.ProviderID), intent.State,
		intent.ArchiveState, intent.CleanupDeadline, intent.CreatedAt, intent.UpdatedAt)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) UpdateCapacityInstanceIntentIfUnchanged(intent *CapacityInstanceIntent, expected time.Time) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	changed, err := updateCapacityInstanceIntentWithExecutor(tx, intent, expected)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return changed, nil
}

// CreateCapacityInstanceIntentIfLeaseTermHeld creates a capacity intent only
// while the controller holds the owning execution lease term and provisioning
// attempt token for the same execution slot, stamping intent.ExecutionSlot.
func (s *SQLiteStore) CreateCapacityInstanceIntentIfLeaseTermHeld(intent *CapacityInstanceIntent, requestID, attemptToken, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	if intent == nil || strings.TrimSpace(intent.ID) == "" || strings.TrimSpace(intent.ExecutionTargetID) == "" ||
		strings.TrimSpace(intent.FleetPoolID) == "" || strings.TrimSpace(intent.ClientToken) == "" ||
		strings.TrimSpace(intent.LaunchNonce) == "" || strings.TrimSpace(intent.GeneratorID) == "" {
		return false, errors.New("capacity instance intent identity, target, pool, client token, launch nonce, and generator id are required")
	}
	if intent.ProvisioningRequestID != requestID {
		return false, nil
	}
	slot, slotErr := resolveFencedExecutionSlot(leaseName)
	if slotErr != nil {
		return false, nil
	}
	if intent.State == "" {
		intent.State = CapacityIntentPlanned
	}
	if intent.ArchiveState == "" {
		intent.ArchiveState = CapacityArchivePending
	}
	now := time.Now().UTC()
	if intent.CreatedAt.IsZero() {
		intent.CreatedAt = now
	}
	intent.UpdatedAt = now
	tx, err := s.beginExecutionLeaseTermTransaction(leaseName, leaseOwnerID, leaseGeneration)
	if err != nil || tx == nil {
		return false, err
	}
	defer tx.Rollback()
	poolQuery := `SELECT COALESCE(execution_slot, 0) FROM fleet_pools WHERE id=?`
	if s.db.dialect == storeDialectPostgres {
		poolQuery += ` FOR KEY SHARE`
	}
	var poolSlot int
	if err := tx.QueryRow(poolQuery, strings.TrimSpace(intent.FleetPoolID)).Scan(&poolSlot); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if poolSlot != slot {
		return false, nil
	}
	held, err := capacityAttemptHeldInTransactionForSlot(tx, s.db.dialect, requestID, attemptToken, &slot)
	if err != nil || !held {
		return false, err
	}
	claimed, err := claimReverseGeneratorIdentityTx(tx, strings.TrimSpace(intent.ExecutionTargetID), strings.TrimSpace(intent.GeneratorID))
	if err != nil {
		return false, err
	}
	if !claimed {
		return false, errors.New("capacity generator identity belongs to another execution target")
	}
	intent.ExecutionSlot = slot
	_, err = tx.Exec(`INSERT INTO capacity_instance_intents
		(id, execution_target_id, fleet_pool_id, execution_slot, test_id, provisioning_request_id, client_token,
		 launch_nonce, generator_id, provider_id, state, archive_state, cleanup_deadline, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, intent.ID, intent.ExecutionTargetID,
		intent.FleetPoolID, intent.ExecutionSlot, nullableString(intent.TestID), nullableString(intent.ProvisioningRequestID),
		intent.ClientToken, intent.LaunchNonce, intent.GeneratorID, nullableString(intent.ProviderID), intent.State,
		intent.ArchiveState, intent.CleanupDeadline, intent.CreatedAt, intent.UpdatedAt)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// UpdateCapacityInstanceIntentIfAttemptAndLeaseTermHeld fences observations and
// cleanup against both operator retries/cancellation and controller takeover.
// An empty lease name retains single-controller semantics.
func (s *SQLiteStore) UpdateCapacityInstanceIntentIfAttemptAndLeaseTermHeld(intent *CapacityInstanceIntent, expected time.Time, requestID, attemptToken, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	var tx *storeTx
	var err error
	var expectedSlot *int
	if leaseName != "" {
		slot, slotErr := resolveFencedExecutionSlot(leaseName)
		if slotErr != nil {
			return false, nil
		}
		expectedSlot = &slot
		tx, err = s.beginExecutionLeaseTermTransaction(leaseName, leaseOwnerID, leaseGeneration)
	} else {
		tx, err = s.db.Begin()
	}
	if err != nil || tx == nil {
		return false, err
	}
	defer tx.Rollback()
	held, err := capacityAttemptHeldInTransactionForSlot(tx, s.db.dialect, requestID, attemptToken, expectedSlot)
	if err != nil || !held {
		return false, err
	}
	if intent == nil || intent.ProvisioningRequestID != requestID {
		return false, nil
	}
	var storedRequestID string
	var storedSlot int
	intentQuery := `SELECT COALESCE(provisioning_request_id, ''), COALESCE(execution_slot, 0) FROM capacity_instance_intents WHERE id=?`
	if s.db.dialect == storeDialectPostgres {
		intentQuery += ` FOR UPDATE`
	}
	if err := tx.QueryRow(intentQuery, intent.ID).Scan(&storedRequestID, &storedSlot); err != nil {
		return false, err
	}
	if storedRequestID != requestID || (expectedSlot != nil && storedSlot != *expectedSlot) {
		return false, nil
	}
	changed, err := updateCapacityInstanceIntentWithExecutor(tx, intent, expected)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return changed, nil
}

// UpdateCapacityInstanceIntentIfLeaseTermHeld fences orphan-sweep and cleanup
// mutations against the owning execution lease term when no active attempt
// token exists, enforcing execution-slot ownership on the intent row itself.
func (s *SQLiteStore) UpdateCapacityInstanceIntentIfLeaseTermHeld(intent *CapacityInstanceIntent, expected time.Time, leaseName, leaseOwnerID string, leaseGeneration uint64) (bool, error) {
	if intent == nil || strings.TrimSpace(intent.ID) == "" || expected.IsZero() {
		return false, errors.New("capacity intent id and expected updated_at are required")
	}
	var tx *storeTx
	var err error
	var expectedSlot *int
	if strings.TrimSpace(leaseName) != "" {
		slot, slotErr := resolveFencedExecutionSlot(leaseName)
		if slotErr != nil {
			return false, nil
		}
		expectedSlot = &slot
		tx, err = s.beginExecutionLeaseTermTransaction(leaseName, leaseOwnerID, leaseGeneration)
	} else {
		tx, err = s.db.Begin()
	}
	if err != nil || tx == nil {
		return false, err
	}
	defer tx.Rollback()
	if expectedSlot != nil {
		var storedSlot int
		intentQuery := `SELECT COALESCE(execution_slot, 0) FROM capacity_instance_intents WHERE id=?`
		if s.db.dialect == storeDialectPostgres {
			intentQuery += ` FOR UPDATE`
		}
		if err := tx.QueryRow(intentQuery, strings.TrimSpace(intent.ID)).Scan(&storedSlot); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return false, nil
			}
			return false, err
		}
		if storedSlot != *expectedSlot {
			return false, nil
		}
	}
	changed, err := updateCapacityInstanceIntentWithExecutor(tx, intent, expected)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return changed, nil
}

func updateCapacityInstanceIntentWithExecutor(exec interface {
	Exec(string, ...any) (sql.Result, error)
}, intent *CapacityInstanceIntent, expected time.Time) (bool, error) {
	if intent == nil || expected.IsZero() {
		return false, errors.New("capacity intent and expected updated_at are required")
	}
	intent.UpdatedAt = time.Now().UTC()
	result, err := exec.Exec(`UPDATE capacity_instance_intents SET provider_id=?, state=?, archive_state=?,
		cleanup_deadline=?, updated_at=? WHERE id=? AND updated_at=?`, nullableString(intent.ProviderID),
		intent.State, intent.ArchiveState, intent.CleanupDeadline, intent.UpdatedAt, intent.ID, expected)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}

func (s *SQLiteStore) GetCapacityInstanceIntent(id string) (*CapacityInstanceIntent, error) {
	return scanCapacityInstanceIntent(s.db.QueryRow(capacityInstanceIntentSelect+` WHERE id = ?`, strings.TrimSpace(id)))
}

func (s *SQLiteStore) ListCapacityInstanceIntents(executionTargetID, provisioningRequestID string) ([]*CapacityInstanceIntent, error) {
	query := capacityInstanceIntentSelect + ` WHERE 1=1`
	args := []any{}
	if strings.TrimSpace(executionTargetID) != "" {
		query += ` AND execution_target_id = ?`
		args = append(args, strings.TrimSpace(executionTargetID))
	}
	if strings.TrimSpace(provisioningRequestID) != "" {
		query += ` AND provisioning_request_id = ?`
		args = append(args, strings.TrimSpace(provisioningRequestID))
	}
	query += ` ORDER BY created_at, id`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]*CapacityInstanceIntent, 0)
	for rows.Next() {
		item, err := scanCapacityInstanceIntent(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func capacityAttemptHeldInTransaction(tx *storeTx, dialect storeDialect, requestID, attemptToken string) (bool, error) {
	return capacityAttemptHeldInTransactionForSlot(tx, dialect, requestID, attemptToken, nil)
}

func capacityAttemptHeldInTransactionForSlot(tx *storeTx, dialect storeDialect, requestID, attemptToken string, expectedSlot *int) (bool, error) {
	if requestID == "" || attemptToken == "" {
		return false, errors.New("capacity request and attempt token are required")
	}
	query := `SELECT COALESCE(attempt_token, ''), COALESCE(execution_slot, 0) FROM provisioning_requests WHERE id=?`
	if dialect == storeDialectPostgres {
		query += ` FOR UPDATE`
	}
	var token string
	var reqSlot int
	if err := tx.QueryRow(query, requestID).Scan(&token, &reqSlot); err != nil {
		return false, err
	}
	if token != attemptToken {
		return false, nil
	}
	if expectedSlot != nil && reqSlot != *expectedSlot {
		return false, nil
	}
	return true, nil
}
