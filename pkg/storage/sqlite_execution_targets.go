package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

var (
	_ ExecutionTargetStore = (*SQLiteStore)(nil)
	_ ExecutionTargetStore = (*PostgresStore)(nil)
)

type executionTargetSpecEnvelope struct {
	AzureContainerApps      *AzureContainerAppsTargetSpec      `json:"azure_container_apps,omitempty"`
	AzureContainerInstances *AzureContainerInstancesTargetSpec `json:"azure_container_instances,omitempty"`
	AWSECSFargate           *AWSECSFargateTargetSpec           `json:"aws_ecs_fargate,omitempty"`
	Static                  *StaticExecutionTargetSpec         `json:"static,omitempty"`
}

func lockExecutionTargetTx(tx *storeTx, id string) (bool, error) {
	result, err := tx.Exec(`UPDATE execution_targets SET updated_at = updated_at WHERE id = ?`, strings.TrimSpace(id))
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}

func marshalExecutionTargetSpec(target *ExecutionTarget) (string, error) {
	encoded, err := json.Marshal(executionTargetSpecEnvelope{
		AzureContainerApps:      target.AzureContainerApps,
		AzureContainerInstances: target.AzureContainerInstances,
		AWSECSFargate:           target.AWSECSFargate,
		Static:                  target.Static,
	})
	return string(encoded), err
}

func marshalJSONOrDefault(value any, fallback string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fallback
	}
	return string(encoded)
}

const executionTargetSelect = `SELECT id, name, COALESCE(description, ''), kind,
	COALESCE(cloud_connection_id, ''), COALESCE(cluster_connection_id, ''), COALESCE(region, ''),
	COALESCE(connectivity_mode, 'direct'), COALESCE(standing_owner, 'apex'), COALESCE(burst_owner, 'disabled'),
	COALESCE(archive_mode, 'controller_pull'), COALESCE(execution_slot, 0), COALESCE(reverse_token_hash, ''), COALESCE(reverse_token_expires_at, ''),
	COALESCE(reverse_previous_token_hash, ''), COALESCE(reverse_previous_token_valid_until, ''), COALESCE(spec_json, '{}'), COALESCE(runtime_profiles_json, '[]'),
	COALESCE(capabilities_json, '{}'), COALESCE(status, 'active'), last_checked_at,
	COALESCE(last_check_status, ''), COALESCE(last_check_message, ''), COALESCE(labels_json, ''),
	created_at, updated_at FROM execution_targets`

func scanExecutionTarget(row capacityRowScanner) (*ExecutionTarget, error) {
	var target ExecutionTarget
	var specJSON, profilesJSON, capabilitiesJSON, labelsJSON string
	var tokenExpiresAt, previousTokenValidUntil string
	var checked sql.NullTime
	if err := row.Scan(&target.ID, &target.Name, &target.Description, &target.Kind,
		&target.CloudConnectionID, &target.ClusterConnectionID, &target.Region,
		&target.ConnectivityMode, &target.StandingOwner, &target.BurstOwner,
		&target.ArchiveMode, &target.ExecutionSlot, &target.EnrollmentTokenHash, &tokenExpiresAt, &target.PreviousEnrollmentTokenHash, &previousTokenValidUntil,
		&specJSON, &profilesJSON, &capabilitiesJSON,
		&target.Status, &checked, &target.LastCheckStatus, &target.LastCheckMessage,
		&labelsJSON, &target.CreatedAt, &target.UpdatedAt); err != nil {
		return nil, err
	}
	var spec executionTargetSpecEnvelope
	if err := json.Unmarshal([]byte(specJSON), &spec); err != nil {
		return nil, fmt.Errorf("decode execution target specification: %w", err)
	}
	target.AzureContainerApps = spec.AzureContainerApps
	target.AzureContainerInstances = spec.AzureContainerInstances
	target.AWSECSFargate = spec.AWSECSFargate
	target.Static = spec.Static
	if err := json.Unmarshal([]byte(profilesJSON), &target.RuntimeProfiles); err != nil {
		return nil, fmt.Errorf("decode execution target runtime profiles: %w", err)
	}
	if err := json.Unmarshal([]byte(capabilitiesJSON), &target.Capabilities); err != nil {
		return nil, fmt.Errorf("decode execution target capabilities: %w", err)
	}
	if checked.Valid {
		value := checked.Time
		target.LastCheckedAt = &value
	}
	target.Labels = unmarshalTags(labelsJSON)
	target.EnrollmentTokenConfigured = target.EnrollmentTokenHash != ""
	if tokenExpiresAt != "" {
		parsed, err := time.Parse(time.RFC3339Nano, tokenExpiresAt)
		if err != nil {
			return nil, fmt.Errorf("decode execution target enrollment expiry: %w", err)
		}
		target.EnrollmentTokenExpiresAt = &parsed
	}
	if previousTokenValidUntil != "" {
		parsed, err := time.Parse(time.RFC3339Nano, previousTokenValidUntil)
		if err != nil {
			return nil, fmt.Errorf("decode execution target previous-token validity: %w", err)
		}
		target.PreviousEnrollmentTokenValidUntil = &parsed
	}
	return &target, nil
}

func validateExecutionTargetReferences(tx *storeTx, target *ExecutionTarget) error {
	switch target.Kind {
	case ExecutionTargetKubernetes:
		var id string
		if err := tx.QueryRow(`SELECT id FROM cluster_connections WHERE id = ?`, target.ClusterConnectionID).Scan(&id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errors.New("cluster connection does not exist")
			}
			return err
		}
	case ExecutionTargetAzureContainerApps, ExecutionTargetAWSECSFargate:
		locked, err := lockCloudConnectionTx(tx, target.CloudConnectionID)
		if err != nil {
			return err
		}
		if !locked {
			return errors.New("cloud connection does not exist")
		}
		var provider string
		if err := tx.QueryRow(`SELECT provider FROM cloud_connections WHERE id = ?`, target.CloudConnectionID).Scan(&provider); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errors.New("cloud connection does not exist")
			}
			return err
		}
		expected := CloudProviderAzure
		if target.Kind == ExecutionTargetAWSECSFargate {
			expected = CloudProviderAWS
		}
		if provider != expected {
			return fmt.Errorf("execution target kind %s requires a %s cloud connection", target.Kind, expected)
		}
	}
	return nil
}

type workerSlotLeaseState struct {
	leaseName        string
	owner            string
	gen              int64
	expires          time.Time
	lockedForAdvance bool
}

type workerSlotLeasePrep struct {
	slots      map[int]workerSlotLeaseState
	now        time.Time
	pastExpiry time.Time
}

// prepareWorkerSlotAndPrimaryLeasesTx locks Rank 1 (worker slot leases in
// ascending slot order) BEFORE Rank 2 (Primary controller-execution-leader
// lease) and BEFORE any Rank 4 fleet_pools / execution_targets row locks or
func sortedPositiveExecutionSlots(workerSlots []int) []int {
	if len(workerSlots) == 0 {
		return nil
	}
	seen := make(map[int]struct{}, len(workerSlots))
	slots := make([]int, 0, len(workerSlots))
	for _, slot := range workerSlots {
		if slot < 1 {
			continue
		}
		if _, dup := seen[slot]; dup {
			continue
		}
		seen[slot] = struct{}{}
		slots = append(slots, slot)
	}
	sort.Ints(slots)
	return slots
}

// ensureWorkerSlotLeasesExistBeforeTx seeds missing PostgreSQL worker-slot
// lease rows in auto-commit statements before BeginTx so in-transaction calls
// only lock existing slot rows in ascending order (Rank 1) prior to Rank 2.
func ensureWorkerSlotLeasesExistBeforeTx(ctx context.Context, db *storeDB, workerSlots []int) error {
	if db == nil || db.dialect != storeDialectPostgres {
		return nil
	}
	slots := sortedPositiveExecutionSlots(workerSlots)
	if len(slots) == 0 {
		return nil
	}
	for _, slot := range slots {
		leaseName, err := ExecutionLeaseNameForSlot(slot)
		if err != nil || leaseName == "" {
			return fmt.Errorf("invalid target execution slot %d", slot)
		}
		if _, err := db.leasePoolFor(leaseName).ExecContext(ctx, `INSERT INTO scheduler_leases (name, owner_id, generation, acquired_at, expires_at, updated_at, slot_aware)
			SELECT ?, '', GREATEST(1, COALESCE((SELECT MAX(generation) FROM scheduler_leases WHERE name = ? OR name LIKE 'controller-execution-slot-%'), 0) + 1), clock_timestamp(), clock_timestamp() - INTERVAL '1 second', clock_timestamp(), TRUE
			WHERE set_config('apexload.slot_aware', '1', true) = '1'
			ON CONFLICT(name) DO NOTHING`,
			leaseName, ExecutionLeaseName); err != nil {
			return err
		}
	}
	return nil
}

// prepareWorkerSlotAndPrimaryLeasesTx locks worker slot lease rows in
// ascending slot order (Rank 1) and checks/locks the Primary slot-0 execution
// lease (Rank 2) before returning to any Rank 4+ execution_targets or fleet_pools
// mutations, preventing Rank 4 -> Rank 2 inversions when
// apexload_guard_scheduler_leases_slot_aware runs on worker slot lease updates.
func prepareWorkerSlotAndPrimaryLeasesTx(ctx context.Context, tx *storeTx, dialect storeDialect, workerSlots []int, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool) (bool, workerSlotLeasePrep, error) {
	return prepareWorkerSlotAndPrimaryLeasesForMutationTx(ctx, tx, dialect, workerSlots, primaryOwnerID, primaryGeneration, fencePrimary, true)
}

func prepareWorkerSlotAndPrimaryLeasesForMutationTx(ctx context.Context, tx *storeTx, dialect storeDialect, workerSlots []int, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool, lockWorkerLeases bool) (bool, workerSlotLeasePrep, error) {
	prep := workerSlotLeasePrep{}
	// Slot 0's lease state is read (and locked) here only for a rebind or
	// slot change, which may fast-forward slot 0 (SO-57). A create never
	// advances slot 0, so it takes no slot 0 lease lock of its own: with
	// scale-out off every pool and target is on slot 0 and an unfenced write
	// must not lock that row (invariant 9). A fenced write (scale-out on)
	// still locks it through the Primary fence (fencePrimary).
	includeZero := false
	for _, s := range workerSlots {
		if s == 0 && lockWorkerLeases {
			includeZero = true
			break
		}
	}
	slots := sortedPositiveExecutionSlots(workerSlots)

	if len(slots) > 0 || includeZero {
		now, err := preciseDatabaseTime(tx, dialect)
		if err != nil {
			return false, prep, err
		}
		pastExpiry := now.Add(-time.Second)
		prep.now = now
		prep.pastExpiry = pastExpiry
		prep.slots = make(map[int]workerSlotLeaseState, len(slots)+1)

		workerLeaseReadQuery := `SELECT COALESCE(owner_id, ''), COALESCE(generation, 0), expires_at FROM scheduler_leases WHERE name = ?`
		workerLeaseLockQuery := workerLeaseReadQuery
		if dialect == storeDialectPostgres {
			workerLeaseLockQuery += ` FOR UPDATE`
		}
		primaryLeaseQuery := `SELECT COALESCE(owner_id, ''), COALESCE(generation, 0), expires_at FROM scheduler_leases WHERE name = ?`
		if dialect == storeDialectPostgres {
			primaryLeaseQuery += ` FOR UPDATE`
		}
		var missingSlots []int
		anyLockedWorker := false
		for _, slot := range slots {
			leaseName, lErr := ExecutionLeaseNameForSlot(slot)
			if lErr != nil || leaseName == "" {
				return false, prep, fmt.Errorf("invalid target execution slot %d", slot)
			}
			var (
				owner   string
				gen     int64
				expires time.Time
			)
			query := workerLeaseReadQuery
			lockedThisSlot := false
			if lockWorkerLeases {
				query = workerLeaseLockQuery
				lockedThisSlot = true
			}
			if err := tx.QueryRowContext(ctx, query, leaseName).Scan(&owner, &gen, &expires); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					if dialect == storeDialectPostgres {
						missingSlots = append(missingSlots, slot)
					} else {
						prep.slots[slot] = workerSlotLeaseState{leaseName: leaseName}
					}
					continue
				}
				return false, prep, err
			}
			// SO-20: For pool/target creation (lockWorkerLeases=false), never lock a
			// live worker lease row FOR UPDATE. Only when the worker slot lease is
			// unowned or expired and will be advanced at commit do we lock it in Rank 1
			// order before Rank 2 / Rank 4 locks so Postgres never sees Rank 4 -> Rank 1/2.
			if !lockWorkerLeases && (strings.TrimSpace(owner) == "" || !expires.After(now)) {
				if dialect == storeDialectPostgres {
					if err := tx.QueryRowContext(ctx, workerLeaseLockQuery, leaseName).Scan(&owner, &gen, &expires); err != nil {
						if errors.Is(err, sql.ErrNoRows) {
							missingSlots = append(missingSlots, slot)
							continue
						}
						return false, prep, err
					}
					lockedThisSlot = true
				}
			}
			if lockedThisSlot {
				anyLockedWorker = true
			}
			canAdvance := lockedThisSlot || (!lockWorkerLeases && dialect != storeDialectPostgres)
			lockedForAdvance := canAdvance && (lockWorkerLeases || strings.TrimSpace(owner) == "" || !expires.After(now))
			prep.slots[slot] = workerSlotLeaseState{
				leaseName:        leaseName,
				owner:            owner,
				gen:              gen,
				expires:          expires,
				lockedForAdvance: lockedForAdvance,
			}
		}
		if dialect == storeDialectPostgres && len(missingSlots) > 0 {
			return false, prep, fmt.Errorf("worker execution slot lease(s) %v must be created via ensureWorkerSlotLeasesExistBeforeTx prior to transaction", missingSlots)
		}
		if fencePrimary {
			held, err := schedulerLeaseTermHeldInTransactionContext(ctx, tx, dialect, ExecutionLeaseName, strings.TrimSpace(primaryOwnerID), primaryGeneration)
			if err != nil || !held {
				return false, prep, err
			}
		}
		if includeZero {
			var (
				owner   string
				gen     int64
				expires time.Time
			)
			if err := tx.QueryRowContext(ctx, primaryLeaseQuery, ExecutionLeaseName).Scan(&owner, &gen, &expires); err == nil {
				prep.slots[0] = workerSlotLeaseState{
					leaseName: ExecutionLeaseName,
					owner:     owner,
					gen:       gen,
					expires:   expires,
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return false, prep, err
			}
		} else if !fencePrimary && dialect == storeDialectPostgres && len(slots) > 0 && anyLockedWorker {
			// Even on unfenced compatibility/storage calls, acquire Rank 2 before any
			// Rank 4 lock so updating a worker lease below never acquires Rank 2 after Rank 4.
			var leaderName string
			if err := tx.QueryRowContext(ctx, `SELECT name FROM scheduler_leases WHERE name = ? FOR UPDATE`, ExecutionLeaseName).Scan(&leaderName); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return false, prep, err
			}
		}
		return true, prep, nil
	}
	if fencePrimary {
		held, err := schedulerLeaseTermHeldInTransactionContext(ctx, tx, dialect, ExecutionLeaseName, strings.TrimSpace(primaryOwnerID), primaryGeneration)
		if err != nil || !held {
			return false, prep, err
		}
	}
	return true, prep, nil
}

func advanceWorkerSlotLeaseGenerationTx(ctx context.Context, tx *storeTx, dialect storeDialect, prep workerSlotLeasePrep, slot int, rejectIfActive bool) error {
	return advanceWorkerSlotLeaseGenerationWithModeTx(ctx, tx, dialect, prep, slot, rejectIfActive, false)
}

func advanceWorkerSlotLeaseGenerationWithModeTx(ctx context.Context, tx *storeTx, dialect storeDialect, prep workerSlotLeasePrep, slot int, rejectIfActive, preserveActiveHolder bool) error {
	if slot < 0 {
		return nil
	}
	state, ok := prep.slots[slot]
	if !ok {
		return nil
	}
	active := strings.TrimSpace(state.owner) != "" && state.expires.After(prep.now)
	if slot == 0 {
		if !preserveActiveHolder {
			return nil
		}
		if state.gen <= 0 && dialect != storeDialectPostgres {
			return nil
		}
		// Q3 (SO-57): slot 0 needs a generation above the moved generators'
		// high-water mark, GREATEST(target_gen, source_gen)+1. The source
		// slot's lease generation (read under its lock in prep) bounds what
		// the moved generators can hold. When slot 0 already outranks it, the
		// holder keeps its generation and nothing it runs is disturbed.
		sourceGen := int64(0)
		for sourceSlot, sourceState := range prep.slots {
			if sourceSlot != 0 && sourceState.gen > sourceGen {
				sourceGen = sourceState.gen
			}
		}
		if sourceGen == 0 || state.gen > sourceGen {
			return nil
		}
		// The live slot-0 holder adopts the advanced generation in place
		// (executionLeadership.withFastForwardedPrimaryLease). Its generator
		// epoch keeper then claims every slot-0 generator at the new
		// generation without run adoptions, which fences every run still
		// under the old one, and fenced writes carrying the old generation
		// fail. So the advance is refused while slot 0 has a load-generating
		// run or an open preparation; the caller answers 409 and the move can
		// be retried once slot 0 is idle. (A term rotation would instead hand
		// continue-policy runs over and fail the rest: more disruptive than a
		// refused admin move.)
		var slot0Runs, slot0Preparations int64
		if err := tx.QueryRowContext(ctx, `SELECT
			(SELECT COUNT(*) FROM tests WHERE COALESCE(execution_slot, 0) = 0 AND status IN `+loadGeneratingRunStatusIn+`),
			(SELECT COUNT(*) FROM preparations p JOIN tests t ON t.id = p.test_id WHERE COALESCE(t.execution_slot, 0) = 0 AND p.state IN `+preparationOpenIn+`)`,
			joinArgs(loadGeneratingRunStatusArgs, preparationOpenArgs)...).Scan(&slot0Runs, &slot0Preparations); err != nil {
			return err
		}
		if slot0Runs > 0 || slot0Preparations > 0 {
			return fmt.Errorf("%w: cannot move the pool to slot 0 now: its generators hold execution generation %d from slot %s, and slot 0 (generation %d) would have to move above it, which fences slot 0's %d active run(s) and %d open preparation(s); wait until those runs finish (or stop them) and retry the move",
				ErrFleetPoolRebindPoolBusy, sourceGen, sourceSlotsLabel(prep.slots), state.gen, slot0Runs, slot0Preparations)
		}
		var clusterMaxGen int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(generation), 0) FROM scheduler_leases WHERE name = ? OR name LIKE 'controller-execution-slot-%'`,
			ExecutionLeaseName).Scan(&clusterMaxGen); err != nil {
			return err
		}
		const maxLeaseGen = int64(^uint64(0) >> 1)
		newGen := max(state.gen, clusterMaxGen) + 1
		if newGen < 1 || newGen > maxLeaseGen {
			return errors.New("scheduler lease generation exhausted for execution slot")
		}
		_, err := tx.ExecContext(ctx, `UPDATE scheduler_leases
			SET generation = ?, updated_at = ?, slot_aware = ?
			WHERE name = ?`, newGen, prep.now, true, state.leaseName)
		return err
	}
	if active {
		if rejectIfActive {
			return fmt.Errorf("%w: slot %d", ErrFleetPoolRebindTargetSlotActive, slot)
		}
		if !preserveActiveHolder {
			return nil
		}
	} else if !preserveActiveHolder && !state.lockedForAdvance {
		return nil
	}
	if state.gen <= 0 && dialect != storeDialectPostgres {
		return nil
	}
	var clusterMaxGen int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(generation), 0) FROM scheduler_leases WHERE name = ? OR name LIKE 'controller-execution-slot-%'`,
		ExecutionLeaseName).Scan(&clusterMaxGen); err != nil {
		return err
	}
	const maxLeaseGen = int64(^uint64(0) >> 1)
	newGen := max(state.gen, clusterMaxGen) + 1
	if newGen < 1 || newGen > maxLeaseGen {
		return errors.New("scheduler lease generation exhausted for execution slot")
	}
	if active && preserveActiveHolder {
		_, err := tx.ExecContext(ctx, `UPDATE scheduler_leases
			SET generation = ?, updated_at = ?, slot_aware = ?
			WHERE name = ? AND owner_id = ?`, newGen, prep.now, true, state.leaseName, state.owner)
		return err
	}
	// Ending an expired holder's term keeps that holder's own expiry, so a
	// reader can tell how long ago the holder lost its fence: the primary
	// adopts an ended worker term's archive work only a fence headroom past it
	// (SO-30). The WHERE clause already requires that expiry to be past.
	_, err := tx.ExecContext(ctx, `UPDATE scheduler_leases
		SET generation = ?, owner_id = '', expires_at = CASE WHEN COALESCE(owner_id, '') = '' THEN ? ELSE expires_at END, updated_at = ?, slot_aware = ?
		WHERE name = ? AND (COALESCE(owner_id, '') = '' OR expires_at <= ?)`,
		newGen, prep.pastExpiry, prep.now, true, state.leaseName, prep.now)
	return err
}

func (s *SQLiteStore) CreateExecutionTarget(target *ExecutionTarget) error {
	_, err := s.createExecutionTargetInternal(context.Background(), target, "", 0, false)
	return err
}

// CreateExecutionTargetIfLeaseHeld creates an execution target while fenced by
// Primary slot-0 execution lease ownership.
func (s *SQLiteStore) CreateExecutionTargetIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, target *ExecutionTarget) (bool, error) {
	return s.createExecutionTargetInternal(ctx, target, primaryOwnerID, primaryGeneration, true)
}

func (s *SQLiteStore) createExecutionTargetInternal(ctx context.Context, target *ExecutionTarget, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool) (bool, error) {
	if target == nil {
		return false, errors.New("execution target is required")
	}
	if err := target.Validate(); err != nil {
		return false, err
	}
	specJSON, err := marshalExecutionTargetSpec(target)
	if err != nil {
		return false, err
	}
	if err := ensureWorkerSlotLeasesExistBeforeTx(ctx, s.db, []int{target.ExecutionSlot}); err != nil {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	held, prep, err := prepareWorkerSlotAndPrimaryLeasesForMutationTx(ctx, tx, s.db.dialect, []int{target.ExecutionSlot}, primaryOwnerID, primaryGeneration, fencePrimary, false)
	if err != nil || !held {
		return false, err
	}
	if err := validateExecutionTargetReferences(tx, target); err != nil {
		return true, err
	}
	if strings.EqualFold(strings.TrimSpace(target.Kind), ExecutionTargetStatic) && !strings.EqualFold(strings.TrimSpace(target.Status), "disabled") && target.Static != nil {
		if err := validateCrossSlotStaticTargetsTx(ctx, tx, s.db.dialect, target.ExecutionSlot, "", target.ID, target.Static.Targets); err != nil {
			return true, err
		}
	}
	now := localVersionTimestamp()
	if target.CreatedAt.IsZero() {
		target.CreatedAt = now
	}
	target.UpdatedAt = now
	_, err = tx.ExecContext(ctx, `INSERT INTO execution_targets (
		id, name, description, kind, cloud_connection_id, cluster_connection_id, region,
		connectivity_mode, standing_owner, burst_owner, archive_mode, execution_slot, reverse_token_hash,
		reverse_token_expires_at, reverse_previous_token_hash, reverse_previous_token_valid_until,
		spec_json, runtime_profiles_json, capabilities_json, status, labels_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		target.ID, target.Name, target.Description, target.Kind, nullableString(target.CloudConnectionID),
		nullableString(target.ClusterConnectionID), target.Region, target.ConnectivityMode,
		target.StandingOwner, target.BurstOwner, target.ArchiveMode, target.ExecutionSlot, target.EnrollmentTokenHash,
		executionTargetTimeString(target.EnrollmentTokenExpiresAt), target.PreviousEnrollmentTokenHash,
		executionTargetTimeString(target.PreviousEnrollmentTokenValidUntil), specJSON,
		marshalJSONOrDefault(target.RuntimeProfiles, "[]"), marshalJSONOrDefault(target.Capabilities, "{}"),
		target.Status, marshalTags(target.Labels), target.CreatedAt, target.UpdatedAt)
	if err != nil {
		return true, err
	}
	if err := advanceWorkerSlotLeaseGenerationTx(ctx, tx, s.db.dialect, prep, target.ExecutionSlot, false); err != nil {
		return true, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *SQLiteStore) UpdateExecutionTargetIfUnchanged(target *ExecutionTarget, expected time.Time) (bool, error) {
	held, updated, err := s.updateExecutionTargetIfUnchangedInternal(context.Background(), target, expected, "", 0, false)
	if !held && err == nil {
		return false, nil
	}
	return updated, err
}

// UpdateExecutionTargetIfUnchangedIfLeaseHeld updates an execution target while
// fenced by Primary slot-0 execution lease ownership.
func (s *SQLiteStore) UpdateExecutionTargetIfUnchangedIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, target *ExecutionTarget, expected time.Time) (bool, bool, error) {
	return s.updateExecutionTargetIfUnchangedInternal(ctx, target, expected, primaryOwnerID, primaryGeneration, true)
}

func (s *SQLiteStore) updateExecutionTargetIfUnchangedInternal(ctx context.Context, target *ExecutionTarget, expected time.Time, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool) (bool, bool, error) {
	if target == nil || expected.IsZero() {
		return false, false, errors.New("execution target and expected updated_at are required")
	}
	if err := target.Validate(); err != nil {
		return false, false, err
	}
	specJSON, err := marshalExecutionTargetSpec(target)
	if err != nil {
		return false, false, err
	}
	runtimeProfilesJSON := marshalJSONOrDefault(target.RuntimeProfiles, "[]")
	var preSlot int
	if scanErr := s.db.QueryRowContext(ctx, `SELECT COALESCE(execution_slot, 0) FROM execution_targets WHERE id = ?`, target.ID).Scan(&preSlot); scanErr != nil && !errors.Is(scanErr, sql.ErrNoRows) {
		return false, false, scanErr
	}
	if err := ensureWorkerSlotLeasesExistBeforeTx(ctx, s.db, []int{preSlot, target.ExecutionSlot}); err != nil {
		return false, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()
	// Lease rows are locked only for a slot change, the one update that
	// advances them. Any other update (every update with scale-out off) takes
	// no lease lock beyond the Primary fence.
	var leaseSlots []int
	if preSlot != target.ExecutionSlot {
		leaseSlots = []int{preSlot, target.ExecutionSlot}
	}
	held, prep, err := prepareWorkerSlotAndPrimaryLeasesTx(ctx, tx, s.db.dialect, leaseSlots, primaryOwnerID, primaryGeneration, fencePrimary)
	if err != nil || !held {
		return false, false, err
	}
	locked, err := lockExecutionTargetTx(tx, target.ID)
	if err != nil {
		return true, false, err
	}
	if !locked {
		return true, false, nil
	}
	var current time.Time
	var currentRaw, currentKind, currentCloudConnectionID, currentClusterConnectionID, currentRegion string
	var currentConnectivityMode, currentStandingOwner, currentBurstOwner, currentArchiveMode string
	var currentExecutionSlot int
	var currentSpecJSON, currentRuntimeProfilesJSON string
	if err := tx.QueryRowContext(ctx, `SELECT updated_at, CAST(updated_at AS TEXT), kind,
		COALESCE(cloud_connection_id, ''), COALESCE(cluster_connection_id, ''), COALESCE(region, ''),
		COALESCE(connectivity_mode, 'direct'), COALESCE(standing_owner, 'apex'),
		COALESCE(burst_owner, 'disabled'), COALESCE(archive_mode, 'controller_pull'),
		COALESCE(execution_slot, 0), COALESCE(spec_json, '{}'), COALESCE(runtime_profiles_json, '[]')
		FROM execution_targets WHERE id = ?`, target.ID).Scan(&current, &currentRaw, &currentKind,
		&currentCloudConnectionID, &currentClusterConnectionID, &currentRegion, &currentConnectivityMode,
		&currentStandingOwner, &currentBurstOwner, &currentArchiveMode, &currentExecutionSlot, &currentSpecJSON,
		&currentRuntimeProfilesJSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, false, nil
		}
		return true, false, err
	}
	if !current.Equal(expected) || currentExecutionSlot != preSlot {
		return true, false, nil
	}
	placementChanged := currentKind != target.Kind ||
		currentCloudConnectionID != target.CloudConnectionID ||
		currentClusterConnectionID != target.ClusterConnectionID ||
		currentRegion != target.Region ||
		currentConnectivityMode != target.ConnectivityMode ||
		currentStandingOwner != target.StandingOwner ||
		currentBurstOwner != target.BurstOwner ||
		currentArchiveMode != target.ArchiveMode ||
		currentExecutionSlot != target.ExecutionSlot ||
		currentSpecJSON != specJSON ||
		currentRuntimeProfilesJSON != runtimeProfilesJSON
	if placementChanged {
		references, err := countExecutionTargetReferencesTx(ctx, tx, target.ID)
		if err != nil {
			return true, false, err
		}
		if references > 0 {
			return true, false, ErrExecutionTargetReferenced
		}
	}
	if err := validateExecutionTargetReferences(tx, target); err != nil {
		return true, false, err
	}
	if strings.EqualFold(strings.TrimSpace(target.Kind), ExecutionTargetStatic) && !strings.EqualFold(strings.TrimSpace(target.Status), "disabled") && target.Static != nil {
		if err := validateCrossSlotStaticTargetsTx(ctx, tx, s.db.dialect, target.ExecutionSlot, "", target.ID, target.Static.Targets); err != nil {
			return true, false, err
		}
	}
	target.UpdatedAt = localVersionTimestamp()
	result, err := tx.ExecContext(ctx, `UPDATE execution_targets SET name = ?, description = ?, kind = ?,
		cloud_connection_id = ?, cluster_connection_id = ?, region = ?, connectivity_mode = ?,
		standing_owner = ?, burst_owner = ?, archive_mode = ?, execution_slot = ?, reverse_token_hash = ?, reverse_token_expires_at = ?,
		reverse_previous_token_hash = ?, reverse_previous_token_valid_until = ?, spec_json = ?, runtime_profiles_json = ?,
		capabilities_json = ?, status = ?, labels_json = ?, updated_at = ?
		WHERE id = ? AND CAST(updated_at AS TEXT) = ?`, target.Name, target.Description, target.Kind,
		nullableString(target.CloudConnectionID), nullableString(target.ClusterConnectionID), target.Region,
		target.ConnectivityMode, target.StandingOwner, target.BurstOwner, target.ArchiveMode, target.ExecutionSlot, target.EnrollmentTokenHash,
		executionTargetTimeString(target.EnrollmentTokenExpiresAt), target.PreviousEnrollmentTokenHash,
		executionTargetTimeString(target.PreviousEnrollmentTokenValidUntil), specJSON,
		runtimeProfilesJSON, marshalJSONOrDefault(target.Capabilities, "{}"),
		target.Status, marshalTags(target.Labels), target.UpdatedAt, target.ID, currentRaw)
	if err != nil {
		return true, false, err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return true, false, err
	}
	if currentExecutionSlot != target.ExecutionSlot {
		if target.ExecutionSlot >= 1 {
			var busyTarget bool
			reqQuery := `SELECT EXISTS (SELECT 1 FROM provisioning_requests WHERE execution_slot = ? AND LOWER(TRIM(COALESCE(status, ''))) NOT IN ` + provisioningRequestFinishedIn + `)`
			if err := tx.QueryRowContext(ctx, reqQuery, append([]any{target.ExecutionSlot}, provisioningRequestFinishedArgs...)...).Scan(&busyTarget); err != nil {
				return false, false, err
			}
			if busyTarget {
				return true, false, fmt.Errorf("%w: target slot %d has active provisioning requests", ErrFleetPoolRebindPoolBusy, target.ExecutionSlot)
			}
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM capacity_instance_intents WHERE execution_slot = ? AND state <> ?)`, target.ExecutionSlot, CapacityIntentTerminated).Scan(&busyTarget); err != nil {
				return false, false, err
			}
			if busyTarget {
				return true, false, fmt.Errorf("%w: target slot %d has non-terminated capacity intents", ErrFleetPoolRebindPoolBusy, target.ExecutionSlot)
			}
		}
		// Only runs on the two slots involved are read and locked: a run
		// bound to another (busy) slot never blocks or is blocked by the move.
		testsQuery := `SELECT id, COALESCE(status, ''), COALESCE(execution_slot, 0), COALESCE(placement_state, 'unbound'), COALESCE(grant_slot, 0), COALESCE(assignment_json, '')
			FROM tests
			WHERE (status IS NULL OR status NOT IN ` + terminalRunStatusIn + ` OR COALESCE(placement_state, 'unbound') = 'in_window')
				AND ` + rebindInvolvedTestsPredicate + `
			ORDER BY id`
		if s.db.dialect == storeDialectPostgres {
			testsQuery += ` FOR UPDATE`
		}
		testRows, qErr := tx.QueryContext(ctx, testsQuery, joinArgs(terminalRunStatusArgs, rebindInvolvedTestsArgs(currentExecutionSlot, target.ExecutionSlot, false))...)
		if qErr != nil {
			return false, false, qErr
		}
		type targetMoveTest struct {
			id, status, placementState, assignPoolID string
			execSlot, grantSlot                      int
		}
		var moveCandidates []targetMoveTest
		for testRows.Next() {
			var c targetMoveTest
			var assignJSON string
			if sErr := testRows.Scan(&c.id, &c.status, &c.execSlot, &c.placementState, &c.grantSlot, &assignJSON); sErr != nil {
				_ = testRows.Close()
				return false, false, sErr
			}
			if strings.TrimSpace(assignJSON) != "" && strings.TrimSpace(assignJSON) != "null" {
				var assign struct {
					PoolID string `json:"pool_id"`
				}
				_ = json.Unmarshal([]byte(assignJSON), &assign)
				c.assignPoolID = strings.TrimSpace(assign.PoolID)
			}
			moveCandidates = append(moveCandidates, c)
		}
		if rErr := testRows.Err(); rErr != nil {
			_ = testRows.Close()
			return false, false, rErr
		}
		if cErr := testRows.Close(); cErr != nil {
			return false, false, cErr
		}
		for _, c := range moveCandidates {
			if target.ExecutionSlot >= 1 && ((c.execSlot == target.ExecutionSlot && (c.placementState == "bound_idle" || c.placementState == "granted" || c.placementState == "in_window")) ||
				(c.grantSlot == target.ExecutionSlot && c.placementState == "granted")) {
				return true, false, fmt.Errorf("%w: target slot %d holds test %q", ErrFleetPoolRebindPoolBusy, target.ExecutionSlot, c.id)
			}
			if c.assignPoolID == "" && rebindTestUsesUnpooledSlot(c.status, c.placementState, c.execSlot, c.grantSlot, currentExecutionSlot) {
				return true, false, fmt.Errorf("%w: unpooled test %q uses slot %d", ErrFleetPoolRebindPoolBusy, c.id, currentExecutionSlot)
			}
			if c.assignPoolID == "" && c.execSlot == currentExecutionSlot && (c.placementState != "granted" || c.grantSlot == currentExecutionSlot) {
				var hasPrepOrPod bool
				if err := tx.QueryRowContext(ctx, `SELECT CASE WHEN
					EXISTS (SELECT 1 FROM preparations WHERE test_id = ? AND state IN `+preparationOpenIn+`)
					OR EXISTS (SELECT 1 FROM pod_capacity_reservations WHERE test_id = ? AND LOWER(TRIM(COALESCE(state, ''))) <> 'released')
					THEN 1 ELSE 0 END`, joinArgs([]any{c.id}, preparationOpenArgs, []any{c.id})...).Scan(&hasPrepOrPod); err != nil {
					return false, false, err
				}
				if hasPrepOrPod {
					return true, false, fmt.Errorf("%w: unpooled test %q on slot %d has active preparation or pod reservation", ErrFleetPoolRebindPoolBusy, c.id, currentExecutionSlot)
				}
			}
		}
		if currentExecutionSlot >= 1 {
			if err := advanceWorkerSlotLeaseGenerationWithModeTx(ctx, tx, s.db.dialect, prep, currentExecutionSlot, false, false); err != nil {
				return true, false, err
			}
		}
		if err := advanceWorkerSlotLeaseGenerationWithModeTx(ctx, tx, s.db.dialect, prep, target.ExecutionSlot, false, true); err != nil {
			return true, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, true, nil
}

func executionTargetTimeString(value *time.Time) any {
	if value == nil || value.IsZero() {
		return nil
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func (s *SQLiteStore) UpdateExecutionTargetHealth(id, status, message string, checkedAt time.Time, capabilities TargetCapabilities) error {
	_, err := s.updateExecutionTargetHealthInternal(context.Background(), id, status, message, checkedAt, capabilities, "", 0, false)
	return err
}

// UpdateExecutionTargetHealthIfLeaseHeld persists execution target probe
// health while fenced by Primary slot-0 execution lease ownership.
func (s *SQLiteStore) UpdateExecutionTargetHealthIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, id, status, message string, checkedAt time.Time, capabilities TargetCapabilities) (bool, error) {
	return s.updateExecutionTargetHealthInternal(ctx, id, status, message, checkedAt, capabilities, primaryOwnerID, primaryGeneration, true)
}

func (s *SQLiteStore) updateExecutionTargetHealthInternal(ctx context.Context, id, status, message string, checkedAt time.Time, capabilities TargetCapabilities, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool) (bool, error) {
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
	result, err := tx.ExecContext(ctx, `UPDATE execution_targets SET last_checked_at = ?, last_check_status = ?,
		last_check_message = ?, capabilities_json = ? WHERE id = ?`, checkedAt, status, message,
		marshalJSONOrDefault(capabilities, "{}"), strings.TrimSpace(id))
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
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *SQLiteStore) GetExecutionTarget(id string) (*ExecutionTarget, error) {
	return scanExecutionTarget(s.db.QueryRow(executionTargetSelect+` WHERE id = ?`, strings.TrimSpace(id)))
}

func (s *SQLiteStore) ListExecutionTargets() ([]*ExecutionTarget, error) {
	rows, err := s.db.Query(executionTargetSelect + ` ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	targets := make([]*ExecutionTarget, 0)
	for rows.Next() {
		target, err := scanExecutionTarget(rows)
		if err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	return targets, rows.Err()
}

func (s *SQLiteStore) DeleteExecutionTargetIfUnreferenced(id string) (bool, error) {
	held, deleted, err := s.deleteExecutionTargetIfUnreferencedInternal(context.Background(), id, "", 0, false)
	if !held && err == nil {
		return false, nil
	}
	return deleted, err
}

// DeleteExecutionTargetIfUnreferencedIfLeaseHeld deletes an unreferenced execution
// target while fenced by Primary slot-0 execution lease ownership.
func (s *SQLiteStore) DeleteExecutionTargetIfUnreferencedIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, id string) (bool, bool, error) {
	return s.deleteExecutionTargetIfUnreferencedInternal(ctx, id, primaryOwnerID, primaryGeneration, true)
}

func (s *SQLiteStore) deleteExecutionTargetIfUnreferencedInternal(ctx context.Context, id, primaryOwnerID string, primaryGeneration uint64, fencePrimary bool) (bool, bool, error) {
	trimmedID := strings.TrimSpace(id)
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
	locked, err := lockExecutionTargetTx(tx, trimmedID)
	if err != nil {
		return true, false, err
	}
	if !locked {
		return true, false, sql.ErrNoRows
	}
	references, err := countExecutionTargetReferencesTx(ctx, tx, trimmedID)
	if err != nil {
		return true, false, err
	}
	if references > 0 {
		return true, false, nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM reverse_generator_owners WHERE execution_target_id = ?`, trimmedID); err != nil {
		return true, false, err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM execution_targets WHERE id = ?`, trimmedID)
	if err != nil {
		return true, false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return true, false, err
	}
	if affected != 1 {
		return true, false, sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, true, nil
}

func countExecutionTargetReferencesTx(ctx context.Context, tx *storeTx, targetID string) (int, error) {
	var references int
	err := tx.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM fleet_pools WHERE execution_target_id = ?) +
		(SELECT COUNT(*) FROM domain_deployment_targets WHERE default_execution_target_id = ?) +
		(SELECT COUNT(*) FROM domain_execution_target_allowlist WHERE execution_target_id = ?) +
		(SELECT COUNT(*) FROM reverse_generator_owners rgo WHERE rgo.execution_target_id = ? AND NOT EXISTS (
			SELECT 1 FROM capacity_instance_intents ci
			WHERE ci.execution_target_id = rgo.execution_target_id
				AND ci.generator_id = rgo.generator_id
				AND LOWER(TRIM(COALESCE(ci.state, ''))) = ?
		)) +
		(SELECT COUNT(*) FROM capacity_instance_intents WHERE execution_target_id = ? AND LOWER(TRIM(COALESCE(state, ''))) <> ?) +
		(SELECT COUNT(*) FROM provisioning_requests WHERE execution_target_id = ? AND LOWER(TRIM(COALESCE(status, ''))) NOT IN `+provisioningRequestFinishedIn+`)`,
		joinArgs([]any{targetID, targetID, targetID, targetID, CapacityIntentTerminated, targetID, CapacityIntentTerminated, targetID}, provisioningRequestFinishedArgs)...).Scan(&references)
	return references, err
}

func (s *SQLiteStore) ListFleetPoolsForExecutionTarget(id string) ([]*FleetPool, error) {
	rows, err := s.db.Query(fleetPoolSelect+` WHERE execution_target_id = ? ORDER BY name ASC`, strings.TrimSpace(id))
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

// sourceSlotsLabel lists the non-zero slots of a rebind's lease set, for
// operator-facing errors.
func sourceSlotsLabel(slots map[int]workerSlotLeaseState) string {
	ids := make([]int, 0, len(slots))
	for slot := range slots {
		if slot != 0 {
			ids = append(ids, slot)
		}
	}
	sort.Ints(ids)
	parts := make([]string, 0, len(ids))
	for _, slot := range ids {
		parts = append(parts, fmt.Sprint(slot))
	}
	if len(parts) == 0 {
		return "?"
	}
	return strings.Join(parts, ",")
}
