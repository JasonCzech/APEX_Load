package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/runcontract"
)

var (
	ErrTestQuotaExceeded            = errors.New("project or global quota ceiling exceeded")
	ErrTestGrantConflict            = errors.New("test is not eligible for start grant")
	ErrTestGrantInvalid             = errors.New("invalid test start grant request")
	ErrTestQuotaReservationNotFound = errors.New("test quota reservation not found")
	ErrTestQuotaReservationConflict = errors.New("test quota reservation state or fence conflict")
)

// TestQuotaExceededError wraps ErrTestQuotaExceeded with the exceeded scope
// and human-readable admission reason.
type TestQuotaExceededError struct {
	Scope  string
	Reason string
}

func (e *TestQuotaExceededError) Error() string {
	if e == nil {
		return ErrTestQuotaExceeded.Error()
	}
	if strings.TrimSpace(e.Reason) != "" {
		return fmt.Sprintf("%s: %s", ErrTestQuotaExceeded.Error(), e.Reason)
	}
	return ErrTestQuotaExceeded.Error()
}

func (e *TestQuotaExceededError) Unwrap() error { return ErrTestQuotaExceeded }

// TestQuotaReservation mirrors a durable row in test_quota_reservations.
type TestQuotaReservation struct {
	TestID                string     `json:"test_id"`
	ProjectID             string     `json:"project_id"`
	ExecutionSlot         int        `json:"execution_slot"`
	State                 string     `json:"state"`
	ReservedVUsers        int        `json:"reserved_vusers"`
	PoolID                string     `json:"pool_id,omitempty"`
	RecommendedGenerators []string   `json:"recommended_generators,omitempty"`
	WindowStartAt         time.Time  `json:"window_start_at"`
	WindowEndAt           *time.Time `json:"window_end_at,omitempty"`
	GrantID               string     `json:"grant_id,omitempty"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

// TestStartGrantInput carries the Primary-validated admission inputs for
// issuing a single-writer start grant to a worker execution slot.
type TestStartGrantInput struct {
	TestID                   string
	RefKey                   string
	ProjectID                string
	StartTime                time.Time
	TargetSlot               int
	GrantOwnerID             string
	GrantGeneration          uint64
	GrantID                  string
	ReservedVUsers           int
	PoolID                   string
	RecommendedGenerators    []string
	WindowStartAt            time.Time
	WindowEndAt              *time.Time
	GlobalMaxConcurrentTests int
	PersistStartMetadata     bool
	StartAuthorization       any
	StartedBySubject         string
	StartedByDisplayName     string
}

const testQuotaReservationSelect = `SELECT test_id, project_id, COALESCE(execution_slot, 0), state,
	COALESCE(reserved_vusers, 0), COALESCE(pool_id, ''), COALESCE(recommended_generators_json, '[]'),
	window_start_at, window_end_at, COALESCE(grant_id, ''), created_at, updated_at
	FROM test_quota_reservations`

func scanTestQuotaReservation(row rowScanner) (*TestQuotaReservation, error) {
	var (
		res       TestQuotaReservation
		recJSON   string
		windowEnd sql.NullTime
	)
	if err := row.Scan(
		&res.TestID,
		&res.ProjectID,
		&res.ExecutionSlot,
		&res.State,
		&res.ReservedVUsers,
		&res.PoolID,
		&recJSON,
		&res.WindowStartAt,
		&windowEnd,
		&res.GrantID,
		&res.CreatedAt,
		&res.UpdatedAt,
	); err != nil {
		return nil, err
	}
	res.ProjectID = normalizeProjectID(res.ProjectID)
	res.WindowStartAt = res.WindowStartAt.UTC()
	res.CreatedAt = res.CreatedAt.UTC()
	res.UpdatedAt = res.UpdatedAt.UTC()
	if windowEnd.Valid && !windowEnd.Time.IsZero() {
		t := windowEnd.Time.UTC()
		res.WindowEndAt = &t
	}
	if strings.TrimSpace(recJSON) != "" && strings.TrimSpace(recJSON) != "null" {
		_ = json.Unmarshal([]byte(recJSON), &res.RecommendedGenerators)
	}
	if res.RecommendedGenerators == nil {
		res.RecommendedGenerators = []string{}
	}
	return &res, nil
}

func normalizeRecommendedGenerators(generators []string) ([]string, string, error) {
	out := make([]string, 0, len(generators))
	seen := make(map[string]struct{}, len(generators))
	for _, g := range generators {
		g = strings.TrimSpace(g)
		if g == "" {
			continue
		}
		if _, dup := seen[g]; dup {
			continue
		}
		seen[g] = struct{}{}
		out = append(out, g)
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, "", fmt.Errorf("marshal recommended_generators: %w", err)
	}
	return out, string(encoded), nil
}

// IssueTestStartGrantIfLeaseHeld atomically reserves quota and stamps a
// worker-slot start grant under Primary execution leadership (slot 0).
// Returns (false, nil, nil) when the Primary lease term is no longer held.
func (s *SQLiteStore) IssueTestStartGrantIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, input TestStartGrantInput) (bool, *TestQuotaReservation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	input.TestID = strings.TrimSpace(input.TestID)
	input.RefKey = strings.TrimSpace(input.RefKey)
	if input.ProjectID != "" {
		input.ProjectID = normalizeProjectID(input.ProjectID)
	}
	input.GrantOwnerID = strings.TrimSpace(input.GrantOwnerID)
	input.GrantID = strings.TrimSpace(input.GrantID)
	input.PoolID = strings.TrimSpace(input.PoolID)
	if input.TestID == "" || input.TargetSlot < 1 || input.GrantOwnerID == "" || input.GrantGeneration == 0 || input.GrantID == "" || input.ReservedVUsers < 0 {
		return false, nil, fmt.Errorf("%w: target slot >= 1, test_id, grant owner/generation/id, and non-negative reserved_vusers are required", ErrTestGrantInvalid)
	}
	workerLeaseName, err := ExecutionLeaseNameForSlot(input.TargetSlot)
	if err != nil || workerLeaseName == "" {
		return false, nil, fmt.Errorf("%w: invalid target execution slot %d", ErrTestGrantInvalid, input.TargetSlot)
	}
	recGenerators, recGeneratorsJSON, err := normalizeRecommendedGenerators(input.RecommendedGenerators)
	if err != nil {
		return false, nil, err
	}

	tx, err := s.beginExecutionLeaseTermTransactionContext(ctx, ExecutionLeaseName, primaryOwnerID, primaryGeneration)
	if err != nil || tx == nil {
		return false, nil, err
	}
	defer tx.Rollback()

	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return false, nil, err
	}

	// Unlocked verification of target worker term (never lock Rank 1 after Rank 2).
	var (
		workerOwnerID   string
		workerGen       int64
		workerExpiresAt time.Time
	)
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(owner_id, ''), COALESCE(generation, 0), expires_at FROM scheduler_leases WHERE name = ?`, workerLeaseName).
		Scan(&workerOwnerID, &workerGen, &workerExpiresAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil, fmt.Errorf("%w: target worker lease %q does not exist", ErrTestGrantConflict, workerLeaseName)
		}
		return false, nil, err
	}
	if strings.TrimSpace(workerOwnerID) != input.GrantOwnerID || workerGen <= 0 || uint64(workerGen) != input.GrantGeneration || !workerExpiresAt.After(now) {
		return true, nil, fmt.Errorf("%w: target worker lease %q is no longer held by (%q, gen=%d)", ErrTestGrantConflict, workerLeaseName, input.GrantOwnerID, input.GrantGeneration)
	}

	// Peek project_id and timeslot_id so we lock Rank 5 -> Rank 6 -> Rank 7 cleanly.
	var (
		peekProjectID string
		peekTimeslot  sql.NullString
	)
	if err := tx.QueryRowContext(ctx, `SELECT project_id, timeslot_id FROM tests WHERE id = ?`, input.TestID).Scan(&peekProjectID, &peekTimeslot); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil, fmt.Errorf("test %q not found: %w", input.TestID, sql.ErrNoRows)
		}
		return false, nil, err
	}
	projectID := normalizeProjectID(peekProjectID)
	if input.ProjectID != "" && projectID != input.ProjectID {
		return true, nil, fmt.Errorf("%w: test %q project mismatch", ErrTestGrantConflict, input.TestID)
	}

	settings, err := lockProjectSettingsForQuotaTx(ctx, tx, s.db.dialect, projectID)
	if err != nil {
		return true, nil, err
	}

	var timeslotPtr *string
	if peekTimeslot.Valid && strings.TrimSpace(peekTimeslot.String) != "" {
		s := strings.TrimSpace(peekTimeslot.String)
		timeslotPtr = &s
	}
	if err := lockCapacityReservationsForTestMutation(tx, input.TestID, timeslotPtr); err != nil {
		return true, nil, err
	}

	// Lock Rank 7 (tests row).
	testQuery := `SELECT COALESCE(ref_key, ''), project_id, start_time, UPPER(TRIM(COALESCE(status, ''))),
		COALESCE(execution_slot, 0), COALESCE(execution_generation, 0), COALESCE(placement_state, 'unbound'),
		COALESCE(grant_slot, 0), COALESCE(grant_id, ''), COALESCE(assignment_json, ''), COALESCE(execution_plan_approval_json, '')
		FROM tests WHERE id = ?`
	if s.db.dialect == storeDialectPostgres {
		testQuery += ` FOR UPDATE`
	}
	var (
		refKey, durableProjectID, status, placementState, grantID, assignJSON, approvalJSON string
		startTime                                                                           time.Time
		execSlot                                                                            int
		execGen                                                                             uint64
		grantSlot                                                                           int
	)
	if err := tx.QueryRowContext(ctx, testQuery, input.TestID).Scan(
		&refKey, &durableProjectID, &startTime, &status,
		&execSlot, &execGen, &placementState,
		&grantSlot, &grantID, &assignJSON, &approvalJSON,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil, fmt.Errorf("test %q not found: %w", input.TestID, sql.ErrNoRows)
		}
		return true, nil, err
	}
	durableProjectID = normalizeProjectID(durableProjectID)
	if input.RefKey != "" && strings.TrimSpace(refKey) != input.RefKey {
		return true, nil, fmt.Errorf("%w: test %q ref_key mismatch", ErrTestGrantConflict, input.TestID)
	}
	if !input.StartTime.IsZero() {
		lhs := startTime.UTC()
		rhs := input.StartTime.UTC()
		if s.db.dialect == storeDialectPostgres {
			lhs = lhs.Truncate(time.Microsecond)
			rhs = rhs.Truncate(time.Microsecond)
		}
		if !lhs.Equal(rhs) {
			return true, nil, fmt.Errorf("%w: test %q incarnation start_time changed", ErrTestGrantConflict, input.TestID)
		}
	}
	if !runcontract.PreExecutionRunStatuses.Contains(status) {
		return true, nil, fmt.Errorf("%w: test %q in status %q cannot receive a start grant", ErrTestGrantConflict, input.TestID, status)
	}
	if placementState != "unbound" && placementState != "bound_idle" {
		return true, nil, fmt.Errorf("%w: test %q in placement_state %q cannot receive a start grant", ErrTestGrantConflict, input.TestID, placementState)
	}
	if grantSlot != 0 || strings.TrimSpace(grantID) != "" {
		return true, nil, fmt.Errorf("%w: test %q already carries grant %q on slot %d", ErrTestGrantConflict, input.TestID, grantID, grantSlot)
	}
	if placementState == "bound_idle" && execSlot != input.TargetSlot {
		return true, nil, fmt.Errorf("%w: bound_idle test %q is pinned to slot %d, not slot %d", ErrTestGrantConflict, input.TestID, execSlot, input.TargetSlot)
	}

	bypassProjectVUserQuota := executionPlanApprovalAllowsQuotaBurst(approvalJSON, input.ReservedVUsers)
	if err := checkProjectAndGlobalQuotaTx(ctx, tx, s.db.dialect, settings, projectID, input.PoolID, input.ReservedVUsers, input.GlobalMaxConcurrentTests, input.TestID, false, bypassProjectVUserQuota); err != nil {
		return true, nil, err
	}

	windowStart := input.WindowStartAt.UTC()
	if windowStart.IsZero() {
		windowStart = now
	}
	var windowEnd *time.Time
	if input.WindowEndAt != nil && !input.WindowEndAt.IsZero() {
		t := input.WindowEndAt.UTC()
		windowEnd = &t
	}

	if input.PersistStartMetadata {
		startAuthJSON, err := marshalTestField("start_authorization_json", input.StartAuthorization)
		if err != nil {
			return true, nil, fmt.Errorf("marshal start authorization for grant: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tests
			SET placement_state = 'granted',
				intended_slot = ?,
				grant_slot = ?,
				grant_owner_id = ?,
				grant_generation = ?,
				grant_id = ?,
				reserved_vusers = ?,
				start_authorization_json = ?,
				started_by_subject = ?,
				started_by_display_name = ?
			WHERE id = ?`,
			input.TargetSlot, input.TargetSlot, input.GrantOwnerID, int64(input.GrantGeneration), input.GrantID, input.ReservedVUsers,
			startAuthJSON, input.StartedBySubject, input.StartedByDisplayName, input.TestID,
		); err != nil {
			return true, nil, fmt.Errorf("stamp test start grant and metadata: %w", err)
		}
	} else {
		if _, err := tx.ExecContext(ctx, `UPDATE tests
			SET placement_state = 'granted',
				intended_slot = ?,
				grant_slot = ?,
				grant_owner_id = ?,
				grant_generation = ?,
				grant_id = ?,
				reserved_vusers = ?
			WHERE id = ?`,
			input.TargetSlot, input.TargetSlot, input.GrantOwnerID, int64(input.GrantGeneration), input.GrantID, input.ReservedVUsers, input.TestID,
		); err != nil {
			return true, nil, fmt.Errorf("stamp test start grant: %w", err)
		}
	}

	// Grant starts with execution_slot = 0 on test_quota_reservations when unbound,
	// or keeps execSlot if already bound_idle; Worker flips it to fencedSlot + 'active' upon acceptance.
	resSlot := 0
	if execSlot > 0 {
		resSlot = execSlot
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO test_quota_reservations (
			test_id, project_id, execution_slot, state, reserved_vusers, pool_id,
			recommended_generators_json, window_start_at, window_end_at, grant_id, created_at, updated_at
		) VALUES (?, ?, ?, 'granted', ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(test_id) DO UPDATE SET
			project_id = excluded.project_id,
			execution_slot = excluded.execution_slot,
			state = excluded.state,
			reserved_vusers = excluded.reserved_vusers,
			pool_id = excluded.pool_id,
			recommended_generators_json = excluded.recommended_generators_json,
			window_start_at = excluded.window_start_at,
			window_end_at = excluded.window_end_at,
			grant_id = excluded.grant_id,
			updated_at = excluded.updated_at`,
		input.TestID, durableProjectID, resSlot, input.ReservedVUsers, input.PoolID,
		recGeneratorsJSON, windowStart, windowEnd, input.GrantID, now, now,
	); err != nil {
		return true, nil, fmt.Errorf("insert test quota reservation: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	return true, &TestQuotaReservation{
		TestID:                input.TestID,
		ProjectID:             durableProjectID,
		ExecutionSlot:         resSlot,
		State:                 "granted",
		ReservedVUsers:        input.ReservedVUsers,
		PoolID:                input.PoolID,
		RecommendedGenerators: recGenerators,
		WindowStartAt:         windowStart,
		WindowEndAt:           windowEnd,
		GrantID:               input.GrantID,
		CreatedAt:             now,
		UpdatedAt:             now,
	}, nil
}

// RefuseGrantedTestsForTerm atomically reverts all unaccepted 'granted' tests
// issued to the worker term (leaseName, ownerID, generation) while holding
// Rank 1 (worker lease) -> the shared slot guard (lockSlotGuardSharedTx) ->
// Rank 7 (tests/quotas). It never locks slot 0's lease row (SO-09).
func (s *SQLiteStore) RefuseGrantedTestsForTerm(ctx context.Context, leaseName, ownerID string, generation uint64) (bool, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	leaseName = strings.TrimSpace(leaseName)
	ownerID = strings.TrimSpace(ownerID)
	slot, err := resolveFencedExecutionSlot(leaseName)
	if err != nil || slot < 1 {
		return false, 0, fmt.Errorf("refusing granted tests requires a worker slot lease, got %q", leaseName)
	}
	tx, err := s.beginExecutionLeaseTermTransactionContext(ctx, leaseName, ownerID, generation)
	if err != nil || tx == nil {
		return false, 0, err
	}
	defer tx.Rollback()

	if err := lockSlotGuardSharedTx(ctx, tx, s.db.dialect); err != nil {
		return false, 0, err
	}
	refused, err := refuseGrantedTestsForTermTx(ctx, tx, s.db.dialect, slot, ownerID, generation)
	if err != nil {
		return false, 0, err
	}
	if err := tx.Commit(); err != nil {
		return false, 0, err
	}
	return true, refused, nil
}

// refuseGrantedTestsForTermTx reverts all unaccepted 'granted' rows targeting
// (slot, ownerID, generation). Callers MUST already hold Rank 1 (the worker's
// own lease row) and the shared slot guard (lockSlotGuardSharedTx), never
// slot 0's lease row (SO-09). A grant the primary commits after this refusal
// read names a term the caller is about to change or release: the primary
// voids it on the term change, or after ending the expired term
// (sweepExpiredPrimaryGrants), as section 4.4 of the plan requires.
func refuseGrantedTestsForTermTx(ctx context.Context, tx *storeTx, dialect storeDialect, slot int, ownerID string, generation uint64) (int, error) {
	if slot < 1 {
		return 0, nil
	}
	query := `SELECT id, COALESCE(execution_generation, 0)
		FROM tests
		WHERE grant_slot = ? AND grant_owner_id = ? AND grant_generation = ? AND placement_state = 'granted'
		ORDER BY id`
	if dialect == storeDialectPostgres {
		query += ` FOR UPDATE`
	}
	rows, err := tx.QueryContext(ctx, query, slot, ownerID, int64(generation))
	if err != nil {
		return 0, fmt.Errorf("select granted tests for refusal: %w", err)
	}
	type rowItem struct {
		id      string
		execGen int64
	}
	var items []rowItem
	for rows.Next() {
		var item rowItem
		if err := rows.Scan(&item.id, &item.execGen); err != nil {
			_ = rows.Close()
			return 0, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	for _, item := range items {
		revertedPlacement := "unbound"
		if item.execGen > 0 {
			revertedPlacement = "bound_idle"
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tests
			SET placement_state = ?,
				grant_slot = 0,
				grant_owner_id = '',
				grant_generation = 0,
				grant_id = '',
				reserved_vusers = 0
			WHERE id = ? AND grant_slot = ? AND grant_owner_id = ? AND grant_generation = ? AND placement_state = 'granted'`,
			revertedPlacement, item.id, slot, ownerID, int64(generation),
		); err != nil {
			return 0, fmt.Errorf("revert granted test %q: %w", item.id, err)
		}
		if err := deleteTestQuotaReservationTx(ctx, tx, item.id); err != nil {
			return 0, err
		}
	}
	return len(items), nil
}

// VoidTestStartGrantIfLeaseHeld voids an unaccepted 'granted' row under Primary
// leadership (slot 0). When verifiedPeerRefusal is false, voiding requires
// proof that the grant's worker lease term no longer matches scheduler_leases.
func (s *SQLiteStore) VoidTestStartGrantIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID, grantID string, verifiedPeerRefusal bool) (leaseHeld bool, voided bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	testID = strings.TrimSpace(testID)
	grantID = strings.TrimSpace(grantID)
	if testID == "" {
		return false, false, fmt.Errorf("%w: test_id is required", ErrTestGrantInvalid)
	}
	tx, err := s.beginExecutionLeaseTermTransactionContext(ctx, ExecutionLeaseName, primaryOwnerID, primaryGeneration)
	if err != nil || tx == nil {
		return false, false, err
	}
	defer tx.Rollback()

	query := `SELECT COALESCE(placement_state, 'unbound'), COALESCE(execution_generation, 0),
		COALESCE(grant_slot, 0), COALESCE(grant_owner_id, ''), COALESCE(grant_generation, 0), COALESCE(grant_id, '')
		FROM tests WHERE id = ?`
	if s.db.dialect == storeDialectPostgres {
		query += ` FOR UPDATE`
	}
	var (
		placementState, grantOwnerID, durableGrantID string
		execGen, grantGen                            int64
		grantSlot                                    int
	)
	if err := tx.QueryRowContext(ctx, query, testID).Scan(&placementState, &execGen, &grantSlot, &grantOwnerID, &grantGen, &durableGrantID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, false, nil
		}
		return false, false, err
	}
	if placementState != "granted" || (grantID != "" && durableGrantID != grantID) {
		return true, false, nil
	}
	if !verifiedPeerRefusal && grantSlot >= 1 {
		workerLease, leaseErr := ExecutionLeaseNameForSlot(grantSlot)
		if leaseErr != nil {
			return true, false, leaseErr
		}
		var stillSameTerm bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM scheduler_leases sl
			WHERE sl.name = ? AND sl.owner_id = ? AND sl.generation = ?
		)`, workerLease, grantOwnerID, grantGen).Scan(&stillSameTerm); err != nil {
			return false, false, err
		}
		if stillSameTerm {
			return true, false, fmt.Errorf("%w: grant %q on slot %d still matches current lease term without peer refusal", ErrTestGrantConflict, durableGrantID, grantSlot)
		}
	}

	revertedPlacement := "unbound"
	if execGen > 0 {
		revertedPlacement = "bound_idle"
	}
	result, err := tx.ExecContext(ctx, `UPDATE tests
		SET placement_state = ?,
			grant_slot = 0,
			grant_owner_id = '',
			grant_generation = 0,
			grant_id = '',
			reserved_vusers = 0
		WHERE id = ? AND placement_state = 'granted' AND COALESCE(grant_id, '') = ?`,
		revertedPlacement, testID, durableGrantID,
	)
	if err != nil {
		return false, false, fmt.Errorf("void test start grant: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, false, err
	}
	if affected == 0 {
		return true, false, nil
	}
	if err := deleteTestQuotaReservationTx(ctx, tx, testID); err != nil {
		return false, false, err
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, true, nil
}

// ResizeTestQuotaReservationIfLeaseHeld atomically raises (or extends the
// window of) a test's quota reservation under Primary leadership (slot 0).
func (s *SQLiteStore) ResizeTestQuotaReservationIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, newReservedVUsers int, newWindowEndAt *time.Time) (bool, *TestQuotaReservation, error) {
	return s.resizeTestQuotaReservationIfLeaseHeld(ctx, primaryOwnerID, primaryGeneration, testID, 0, 0, false, newReservedVUsers, newWindowEndAt)
}

// ResizeTestQuotaReservationForWorkerTermIfLeaseHeld is like
// ResizeTestQuotaReservationIfLeaseHeld, additionally fencing against stale
// worker execution slots/generations so delayed resize RPCs from a deposed
// worker term cannot inflate reserved_vusers or extend window_end_at on a live run.
func (s *SQLiteStore) ResizeTestQuotaReservationForWorkerTermIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, workerSlot int, workerGeneration uint64, newReservedVUsers int, newWindowEndAt *time.Time) (bool, *TestQuotaReservation, error) {
	return s.resizeTestQuotaReservationIfLeaseHeld(ctx, primaryOwnerID, primaryGeneration, testID, workerSlot, workerGeneration, true, newReservedVUsers, newWindowEndAt)
}

func (s *SQLiteStore) resizeTestQuotaReservationIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, workerSlot int, workerGeneration uint64, requireWorkerFence bool, newReservedVUsers int, newWindowEndAt *time.Time) (bool, *TestQuotaReservation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	testID = strings.TrimSpace(testID)
	if testID == "" || newReservedVUsers < 0 {
		return false, nil, fmt.Errorf("%w: valid test_id and non-negative reserved_vusers are required", ErrTestGrantInvalid)
	}
	tx, err := s.beginExecutionLeaseTermTransactionContext(ctx, ExecutionLeaseName, primaryOwnerID, primaryGeneration)
	if err != nil || tx == nil {
		return false, nil, err
	}
	defer tx.Rollback()

	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return false, nil, err
	}

	var (
		peekProjectID string
		peekTimeslot  sql.NullString
	)
	if err := tx.QueryRowContext(ctx, `SELECT project_id, timeslot_id FROM tests WHERE id = ?`, testID).Scan(&peekProjectID, &peekTimeslot); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil, fmt.Errorf("%w: test %q", ErrTestQuotaReservationNotFound, testID)
		}
		return false, nil, err
	}
	projectID := normalizeProjectID(peekProjectID)
	settings, err := lockProjectSettingsForQuotaTx(ctx, tx, s.db.dialect, projectID)
	if err != nil {
		return true, nil, err
	}
	var timeslotPtr *string
	if peekTimeslot.Valid && strings.TrimSpace(peekTimeslot.String) != "" {
		s := strings.TrimSpace(peekTimeslot.String)
		timeslotPtr = &s
	}
	if err := lockCapacityReservationsForTestMutation(tx, testID, timeslotPtr); err != nil {
		return true, nil, err
	}

	testQuery := `SELECT COALESCE(placement_state, 'unbound'), COALESCE(execution_plan_approval_json, ''), COALESCE(execution_slot, 0), COALESCE(execution_generation, 0) FROM tests WHERE id = ?`
	resQuery := testQuotaReservationSelect + ` WHERE test_id = ?`
	if s.db.dialect == storeDialectPostgres {
		testQuery += ` FOR UPDATE`
		resQuery += ` FOR UPDATE`
	}
	var (
		placementState, approvalJSON string
		currentSlot                  int
		currentGeneration            int64
	)
	if err := tx.QueryRowContext(ctx, testQuery, testID).Scan(&placementState, &approvalJSON, &currentSlot, &currentGeneration); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil, fmt.Errorf("%w: test %q", ErrTestQuotaReservationNotFound, testID)
		}
		return false, nil, err
	}
	if placementState != "granted" && placementState != "in_window" {
		return true, nil, fmt.Errorf("%w: test %q has placement_state %q", ErrTestQuotaReservationConflict, testID, placementState)
	}
	if requireWorkerFence {
		if workerSlot < 1 || workerGeneration == 0 {
			return true, nil, fmt.Errorf("%w: worker_slot >= 1 and execution_generation are required", ErrTestQuotaReservationConflict)
		}
		if currentSlot != workerSlot || currentGeneration <= 0 || uint64(currentGeneration) != workerGeneration {
			return true, nil, fmt.Errorf("%w: test %q execution slot/generation (%d/%d) does not match caller (%d/%d)", ErrTestQuotaReservationConflict, testID, currentSlot, currentGeneration, workerSlot, workerGeneration)
		}
	}
	res, err := scanTestQuotaReservation(tx.QueryRowContext(ctx, resQuery, testID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil, fmt.Errorf("%w: test %q has no quota reservation", ErrTestQuotaReservationNotFound, testID)
		}
		return false, nil, err
	}

	targetVUsers := max(res.ReservedVUsers, newReservedVUsers)
	if targetVUsers > res.ReservedVUsers {
		delta := targetVUsers - res.ReservedVUsers
		bypassProjectVUserQuota := executionPlanApprovalAllowsQuotaBurst(approvalJSON, targetVUsers)
		if err := checkProjectAndGlobalQuotaTx(ctx, tx, s.db.dialect, settings, projectID, res.PoolID, delta, 0, testID, true, bypassProjectVUserQuota); err != nil {
			return true, nil, err
		}
	}
	targetWindowEnd := res.WindowEndAt
	if newWindowEndAt != nil && !newWindowEndAt.IsZero() {
		t := newWindowEndAt.UTC()
		if targetWindowEnd == nil || t.After(*targetWindowEnd) {
			targetWindowEnd = &t
		}
	}

	if _, err := tx.ExecContext(ctx, `UPDATE test_quota_reservations SET reserved_vusers = ?, window_end_at = ?, updated_at = ? WHERE test_id = ?`,
		targetVUsers, targetWindowEnd, now, testID,
	); err != nil {
		return false, nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tests SET reserved_vusers = ? WHERE id = ?`, targetVUsers, testID); err != nil {
		return false, nil, err
	}
	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	res.ReservedVUsers = targetVUsers
	res.WindowEndAt = targetWindowEnd
	res.UpdatedAt = now
	return true, res, nil
}

// ReleaseTestQuotaReservationFloorIfLeaseHeld atomically rolls back unused
// quota overhead down to max(targetReservedVUsers, floorVUsers) without ever
// dropping below an active/ramping ceiling or increasing an existing ceiling.
// floorVUsers is the admitted floor: the caller's admission figure for the
// run's active and ramping ceiling, which is what a start or grant reserved.
// Only a caller that has none (0) gets the floor computed here from the
// stored run.
func (s *SQLiteStore) ReleaseTestQuotaReservationFloorIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, targetReservedVUsers, floorVUsers int, restoredWindowEndAt *time.Time, updateWindowEnd bool) (bool, *TestQuotaReservation, error) {
	return s.releaseTestQuotaReservationFloorIfLeaseHeld(ctx, primaryOwnerID, primaryGeneration, testID, 0, 0, false, targetReservedVUsers, floorVUsers, restoredWindowEndAt, updateWindowEnd)
}

// ReleaseTestQuotaReservationFloorForWorkerTermIfLeaseHeld is like
// ReleaseTestQuotaReservationFloorIfLeaseHeld, additionally fencing against stale
// worker execution generations/slots so delayed worker release/rollback RPCs
// cannot clobber a successor term's reserved_vusers or window_end_at.
func (s *SQLiteStore) ReleaseTestQuotaReservationFloorForWorkerTermIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, workerSlot int, workerGeneration uint64, targetReservedVUsers, floorVUsers int, restoredWindowEndAt *time.Time, updateWindowEnd bool) (bool, *TestQuotaReservation, error) {
	return s.releaseTestQuotaReservationFloorIfLeaseHeld(ctx, primaryOwnerID, primaryGeneration, testID, workerSlot, workerGeneration, true, targetReservedVUsers, floorVUsers, restoredWindowEndAt, updateWindowEnd)
}

func (s *SQLiteStore) releaseTestQuotaReservationFloorIfLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, testID string, workerSlot int, workerGeneration uint64, requireWorkerFence bool, targetReservedVUsers, floorVUsers int, restoredWindowEndAt *time.Time, updateWindowEnd bool) (bool, *TestQuotaReservation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return false, nil, fmt.Errorf("%w: test_id is required", ErrTestGrantInvalid)
	}
	tx, err := s.beginExecutionLeaseTermTransactionContext(ctx, ExecutionLeaseName, primaryOwnerID, primaryGeneration)
	if err != nil || tx == nil {
		return false, nil, err
	}
	defer tx.Rollback()

	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return false, nil, err
	}
	var peekProjectID string
	if err := tx.QueryRowContext(ctx, `SELECT project_id FROM tests WHERE id = ?`, testID).Scan(&peekProjectID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil, fmt.Errorf("%w: test %q", ErrTestQuotaReservationNotFound, testID)
		}
		return false, nil, err
	}
	if _, err := lockProjectSettingsForQuotaTx(ctx, tx, s.db.dialect, normalizeProjectID(peekProjectID)); err != nil {
		return true, nil, err
	}

	testQuery := `SELECT COALESCE(status, ''), COALESCE(placement_state, 'unbound'), COALESCE(execution_slot, 0), COALESCE(execution_generation, 0), COALESCE(timeslot_id, ''), capacity_window_end_at, COALESCE(total_vusers, 0), COALESCE(groups_json, ''), COALESCE(goal_config_json, ''), COALESCE(traffic_profile_json, ''), COALESCE(assignment_json, '') FROM tests WHERE id = ?`
	resQuery := testQuotaReservationSelect + ` WHERE test_id = ?`
	if s.db.dialect == storeDialectPostgres {
		testQuery += ` FOR UPDATE`
		resQuery += ` FOR UPDATE`
	}
	var (
		testStatus                                           string
		placementState                                       string
		currentSlot                                          int
		currentGeneration                                    int64
		timeslotID                                           string
		testCapacityWindowEnd                                sql.NullTime
		totalVUsers                                          int
		groupsJSON, goalJSON, trafficJSON, assignmentJSONRaw string
	)
	if err := tx.QueryRowContext(ctx, testQuery, testID).Scan(&testStatus, &placementState, &currentSlot, &currentGeneration, &timeslotID, &testCapacityWindowEnd, &totalVUsers, &groupsJSON, &goalJSON, &trafficJSON, &assignmentJSONRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil, fmt.Errorf("%w: test %q", ErrTestQuotaReservationNotFound, testID)
		}
		return false, nil, err
	}
	res, err := scanTestQuotaReservation(tx.QueryRowContext(ctx, resQuery, testID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil, fmt.Errorf("%w: test %q", ErrTestQuotaReservationNotFound, testID)
		}
		return false, nil, err
	}
	if placementState != "granted" && placementState != "in_window" {
		return true, nil, fmt.Errorf("%w: test %q has placement_state %q", ErrTestQuotaReservationConflict, testID, placementState)
	}
	if requireWorkerFence {
		if workerGeneration == 0 {
			return true, nil, fmt.Errorf("%w: execution_generation is required", ErrTestQuotaReservationConflict)
		}
		if currentSlot != workerSlot || currentGeneration <= 0 || uint64(currentGeneration) != workerGeneration {
			return true, nil, fmt.Errorf("%w: test %q execution slot/generation (%d/%d) does not match caller (%d/%d)", ErrTestQuotaReservationConflict, testID, currentSlot, currentGeneration, workerSlot, workerGeneration)
		}
	}

	if floorVUsers <= 0 && !runcontract.TerminalRunStatuses.Contains(strings.ToUpper(strings.TrimSpace(testStatus))) {
		// The caller passed no admitted floor (it lost the run or leadership
		// before computing one), so keep the run's peak from its stored
		// definition. A caller's admitted floor is used as given, not raised to
		// this formula, which knows nothing of amplitude, windows or sizing, so
		// a raise rollback ends at what admission reserved (L5).
		floorVUsers, _ = computeRuntimeQuotaCeilingAndPool(totalVUsers, groupsJSON, goalJSON, trafficJSON, assignmentJSONRaw)
	}
	effective := min(res.ReservedVUsers, max(0, max(targetReservedVUsers, floorVUsers)))
	targetWindowEnd := res.WindowEndAt
	if updateWindowEnd {
		if restoredWindowEndAt != nil && !restoredWindowEndAt.IsZero() {
			t := restoredWindowEndAt.UTC()
			targetWindowEnd = &t
		} else {
			targetWindowEnd = nil
		}
		// Never let an out-of-order window rollback move window_end_at behind
		// the test's already-committed capacity_window_end_at. On timeslot-bound
		// runs, capacity_window_end_at stores the bound timeslot's window end
		// rather than the run's execution window, so do not clamp to it.
		if strings.TrimSpace(timeslotID) == "" && testCapacityWindowEnd.Valid && !testCapacityWindowEnd.Time.IsZero() {
			persistedEnd := testCapacityWindowEnd.Time.UTC()
			if targetWindowEnd == nil || persistedEnd.After(*targetWindowEnd) {
				targetWindowEnd = &persistedEnd
			}
		}
	}

	if _, err := tx.ExecContext(ctx, `UPDATE test_quota_reservations SET reserved_vusers = ?, window_end_at = ?, updated_at = ? WHERE test_id = ?`,
		effective, targetWindowEnd, now, testID,
	); err != nil {
		return false, nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tests SET reserved_vusers = ? WHERE id = ?`, effective, testID); err != nil {
		return false, nil, err
	}
	if err := tx.Commit(); err != nil {
		return false, nil, err
	}
	res.ReservedVUsers = effective
	res.WindowEndAt = targetWindowEnd
	res.UpdatedAt = now
	return true, res, nil
}

// GetTestQuotaReservation reads the quota reservation row for testID, if any.
func (s *SQLiteStore) GetTestQuotaReservation(ctx context.Context, testID string) (*TestQuotaReservation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return nil, sql.ErrNoRows
	}
	return scanTestQuotaReservation(s.db.QueryRowContext(ctx, testQuotaReservationSelect+` WHERE test_id = ?`, testID))
}

// ListActiveTestQuotaReservations lists durable test_quota_reservations rows
// optionally scoped to projectID (pass "" or AllProjects for all projects).
func (s *SQLiteStore) ListActiveTestQuotaReservations(ctx context.Context, projectID string) ([]*TestQuotaReservation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	query := testQuotaReservationSelect
	var args []any
	projectID = strings.TrimSpace(projectID)
	if projectID != "" && projectID != AllProjects {
		query += ` WHERE project_id = ?`
		args = append(args, normalizeProjectID(projectID))
	}
	query += ` ORDER BY window_start_at, test_id`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*TestQuotaReservation, 0)
	for rows.Next() {
		item, err := scanTestQuotaReservation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func lockProjectSettingsForQuotaTx(ctx context.Context, tx *storeTx, dialect storeDialect, projectID string) (ProjectSettings, error) {
	if dialect == storeDialectSQLite {
		res, err := tx.ExecContext(ctx, `UPDATE projects SET updated_at = updated_at WHERE id = ?`, projectID)
		if err != nil {
			return ProjectSettings{}, err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return ProjectSettings{}, err
		}
		if affected == 0 {
			return ProjectSettings{}, fmt.Errorf("project %q not found: %w", projectID, sql.ErrNoRows)
		}
	}
	query := `SELECT COALESCE(settings_json, '{}') FROM projects WHERE id = ?`
	if dialect == storeDialectPostgres {
		query += ` FOR UPDATE`
	}
	var raw string
	if err := tx.QueryRowContext(ctx, query, projectID).Scan(&raw); err != nil {
		return ProjectSettings{}, err
	}
	var settings ProjectSettings
	if strings.TrimSpace(raw) != "" && strings.TrimSpace(raw) != "null" {
		if err := json.Unmarshal([]byte(raw), &settings); err != nil {
			return ProjectSettings{}, fmt.Errorf("decode project %q settings: %w", projectID, err)
		}
	}
	return settings, nil
}

type executionPlanApprovalQuotaSnapshot struct {
	ID                 string `json:"id"`
	PlanID             string `json:"plan_id"`
	PlanContentHash    string `json:"plan_content_hash"`
	Policy             string `json:"policy"`
	Status             string `json:"status"`
	ApprovedPeakVUsers int    `json:"approved_peak_vusers"`
}

func executionPlanApprovalAllowsQuotaBurst(rawApprovalJSON string, requestedVUsers int) bool {
	trimmed := strings.TrimSpace(rawApprovalJSON)
	if trimmed == "" || trimmed == "null" {
		return false
	}
	var snap executionPlanApprovalQuotaSnapshot
	if err := json.Unmarshal([]byte(trimmed), &snap); err != nil {
		return false
	}
	return snap.ID != "" &&
		snap.PlanID != "" &&
		snap.PlanContentHash != "" &&
		snap.Policy == "quota_burst" &&
		snap.Status == "approved" &&
		snap.ApprovedPeakVUsers > 0 &&
		requestedVUsers <= snap.ApprovedPeakVUsers
}

func executionPlanApprovalValueAllowsQuotaBurst(value any, requestedVUsers int) bool {
	if value == nil {
		return false
	}
	if s, ok := value.(string); ok {
		return executionPlanApprovalAllowsQuotaBurst(s, requestedVUsers)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return false
	}
	return executionPlanApprovalAllowsQuotaBurst(string(encoded), requestedVUsers)
}

func checkProjectAndGlobalQuotaTx(ctx context.Context, tx *storeTx, dialect storeDialect, settings ProjectSettings, projectID, poolID string, additionalVUsers, globalMaxConcurrentTests int, selfTestID string, skipConcurrencyCheck, bypassProjectVUserQuota bool) error {
	if !skipConcurrencyCheck && globalMaxConcurrentTests > 0 {
		var globalCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM test_quota_reservations WHERE test_id <> ?`, selfTestID).Scan(&globalCount); err != nil {
			return err
		}
		if globalCount >= globalMaxConcurrentTests {
			return &TestQuotaExceededError{
				Scope:  "global_concurrency",
				Reason: fmt.Sprintf("global concurrent test limit (%d) reached", globalMaxConcurrentTests),
			}
		}
	}

	projQuery := `SELECT test_id, COALESCE(reserved_vusers, 0), COALESCE(pool_id, '') FROM test_quota_reservations WHERE project_id = ?`
	if dialect == storeDialectPostgres {
		projQuery += ` FOR UPDATE`
	}
	rows, err := tx.QueryContext(ctx, projQuery, projectID)
	if err != nil {
		return err
	}
	var (
		projectCount  int
		projectVUsers int
		poolCount     int
		poolVUsers    int
	)
	for rows.Next() {
		var (
			rowTestID string
			rowVUsers int
			rowPoolID string
		)
		if err := rows.Scan(&rowTestID, &rowVUsers, &rowPoolID); err != nil {
			_ = rows.Close()
			return err
		}
		rowVUsers = max(0, rowVUsers)
		rowPoolID = strings.TrimSpace(rowPoolID)
		if rowTestID != selfTestID {
			projectCount++
			if poolID != "" && rowPoolID == poolID {
				poolCount++
			}
		}
		projectVUsers += rowVUsers
		if poolID != "" && rowPoolID == poolID {
			poolVUsers += rowVUsers
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	if !skipConcurrencyCheck && settings.MaxConcurrentTests > 0 && projectCount >= settings.MaxConcurrentTests {
		return &TestQuotaExceededError{
			Scope:  "project_concurrency",
			Reason: fmt.Sprintf("project %q concurrent test limit (%d) reached", projectID, settings.MaxConcurrentTests),
		}
	}
	if !bypassProjectVUserQuota && settings.MaxVUsers > 0 && projectVUsers+additionalVUsers > settings.MaxVUsers {
		return &TestQuotaExceededError{
			Scope:  "project_vusers",
			Reason: fmt.Sprintf("project %q VUser limit (%d) exceeded (current %d + additional %d)", projectID, settings.MaxVUsers, projectVUsers, additionalVUsers),
		}
	}
	if poolID != "" && settings.PoolQuotas != nil {
		if pq, ok := settings.PoolQuotas[poolID]; ok {
			if !skipConcurrencyCheck && pq.MaxConcurrentTests > 0 && poolCount >= pq.MaxConcurrentTests {
				return &TestQuotaExceededError{
					Scope:  "pool_concurrency",
					Reason: fmt.Sprintf("pool %q concurrent test limit (%d) reached", poolID, pq.MaxConcurrentTests),
				}
			}
			if pq.MaxVUsers > 0 && poolVUsers+additionalVUsers > pq.MaxVUsers {
				return &TestQuotaExceededError{
					Scope:  "pool_vusers",
					Reason: fmt.Sprintf("pool %q VUser limit (%d) exceeded (current %d + additional %d)", poolID, pq.MaxVUsers, poolVUsers, additionalVUsers),
				}
			}
		}
	}
	return nil
}

func computeTestQuotaCeilingAndPool(test *TestRecord) (int, string) {
	if test == nil {
		return 0, ""
	}
	if test.PrecomputedQuotaCeiling > 0 {
		var assign struct {
			PoolID string `json:"pool_id"`
		}
		if test.Assignment != nil {
			if raw, err := json.Marshal(test.Assignment); err == nil {
				_ = json.Unmarshal(raw, &assign)
			}
		}
		ceiling := test.PrecomputedQuotaCeiling
		if test.ReservedVUsers > ceiling {
			ceiling = test.ReservedVUsers
		}
		return ceiling, strings.TrimSpace(assign.PoolID)
	}
	var groupsBytes, goalBytes, trafficBytes, assignBytes []byte
	if test.Groups != nil {
		groupsBytes, _ = json.Marshal(test.Groups)
	}
	if test.GoalConfig != nil {
		goalBytes, _ = json.Marshal(test.GoalConfig)
	}
	if test.TrafficProfile != nil {
		trafficBytes, _ = json.Marshal(test.TrafficProfile)
	}
	if test.Assignment != nil {
		assignBytes, _ = json.Marshal(test.Assignment)
	}
	ceiling, poolID := computeRuntimeQuotaCeilingAndPool(test.TotalVUsers, string(groupsBytes), string(goalBytes), string(trafficBytes), string(assignBytes))
	if test.ReservedVUsers > ceiling {
		ceiling = test.ReservedVUsers
	}
	return ceiling, poolID
}

// computeRuntimeQuotaCeilingAndPool computes the VUser reservation ceiling and
// target pool using the runtime TrafficProfile JSON shape (runtime_target and
// mappings[].peak_target / points[].target) alongside static group stages and goal max_vusers.
func computeRuntimeQuotaCeilingAndPool(totalVUsers int, groupsJSON, goalJSON, trafficJSON, assignmentJSON string) (int, string) {
	var assign struct {
		PoolID              string `json:"pool_id"`
		RecoverySpareVUsers int    `json:"recovery_spare_vusers"`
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
	return peak + max(0, assign.RecoverySpareVUsers), strings.TrimSpace(assign.PoolID)
}

func maxStoredGroupsRampDown(groups any) time.Duration {
	if groups == nil {
		return 0
	}
	var raw []byte
	switch v := groups.(type) {
	case string:
		raw = []byte(strings.TrimSpace(v))
	case []byte:
		raw = v
	case json.RawMessage:
		raw = v
	default:
		var err error
		raw, err = json.Marshal(groups)
		if err != nil {
			return 0
		}
	}
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var parsed []struct {
		RampDown string          `json:"ramp_down"`
		Stages   json.RawMessage `json:"stages"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return 0
	}
	var maxRamp time.Duration
	for _, g := range parsed {
		st := strings.TrimSpace(string(g.Stages))
		if st != "" && st != "null" && st != "[]" {
			continue
		}
		if d, err := time.ParseDuration(strings.TrimSpace(g.RampDown)); err == nil && d > maxRamp {
			maxRamp = d
		}
	}
	return maxRamp
}

func computeFiniteTestQuotaWindowEnd(
	ws, now time.Time,
	stopAt *time.Time,
	terminationMode string,
	durationNs int64,
	startDelayRaw string,
	resourceBaseline bool,
	cumulativePauseNs int64,
	pausedAt *time.Time,
	groups any,
) *time.Time {
	ws = ws.UTC()
	now = now.UTC()
	if stopAt != nil && !stopAt.IsZero() {
		end := stopAt.UTC().Truncate(time.Microsecond)
		if !end.After(ws) {
			end = ws.Add(time.Second)
		}
		return &end
	}
	if strings.EqualFold(strings.TrimSpace(terminationMode), "iterations") {
		return nil
	}
	dur := time.Minute
	if durationNs > 0 {
		dur = time.Duration(durationNs)
	}
	var startDelay time.Duration
	if d, err := time.ParseDuration(strings.TrimSpace(startDelayRaw)); err == nil && d > 0 {
		startDelay = d
	}
	var preBaseline, postBaseline time.Duration
	if resourceBaseline {
		preBaseline, postBaseline = 5*time.Minute, 5*time.Minute
	}
	pauseExt := max(time.Duration(0), time.Duration(cumulativePauseNs))
	if pausedAt != nil && !pausedAt.IsZero() && now.After(pausedAt.UTC()) {
		pauseExt += now.Sub(pausedAt.UTC())
	}
	end := ws.Add(startDelay + preBaseline + dur + pauseExt + maxStoredGroupsRampDown(groups) + postBaseline).UTC()
	if !end.After(ws) {
		end = ws.Add(time.Minute)
	}
	return &end
}

func upsertLocalActiveTestQuotaReservationTx(ctx context.Context, tx *storeTx, test *TestRecord, slot int, now time.Time) error {
	if test == nil {
		return nil
	}
	nowUTC := now.UTC()
	reserved, poolID := computeTestQuotaCeilingAndPool(test)
	test.ReservedVUsers = reserved
	hasTimeslot := test.TimeslotID != nil && strings.TrimSpace(*test.TimeslotID) != ""
	hasStarted := test.StartedAt != nil && !test.StartedAt.IsZero()
	usableStoredWindow := !hasTimeslot && test.CapacityWindowStartAt != nil && !test.CapacityWindowStartAt.IsZero() &&
		(hasStarted || !test.CapacityWindowStartAt.UTC().Before(nowUTC))
	ws := nowUTC
	if usableStoredWindow {
		ws = test.CapacityWindowStartAt.UTC()
	} else if hasStarted {
		ws = test.StartedAt.UTC()
	}
	var we *time.Time
	if !hasTimeslot && test.CapacityWindowEndAt != nil && !test.CapacityWindowEndAt.IsZero() &&
		(hasStarted || (usableStoredWindow && test.CapacityWindowEndAt.UTC().After(ws))) {
		t := test.CapacityWindowEndAt.UTC()
		we = &t
	} else {
		we = computeFiniteTestQuotaWindowEnd(
			ws, nowUTC, test.StopAt, test.TerminationMode,
			test.Duration, test.StartDelay, test.ResourceBaseline,
			test.CumulativePause, test.PausedAt, test.Groups,
		)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tests SET reserved_vusers = ? WHERE id = ?`, reserved, test.ID); err != nil {
		return fmt.Errorf("update tests.reserved_vusers: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO test_quota_reservations (
			test_id, project_id, execution_slot, state, reserved_vusers, pool_id,
			recommended_generators_json, window_start_at, window_end_at, grant_id, created_at, updated_at
		) VALUES (?, ?, ?, 'active', ?, ?, '[]', ?, ?, '', ?, ?)
		ON CONFLICT(test_id) DO UPDATE SET
			project_id = excluded.project_id,
			execution_slot = excluded.execution_slot,
			state = 'active',
			reserved_vusers = excluded.reserved_vusers,
			pool_id = excluded.pool_id,
			window_start_at = excluded.window_start_at,
			window_end_at = excluded.window_end_at,
			grant_id = '',
			updated_at = excluded.updated_at`,
		test.ID, normalizeProjectID(test.ProjectID), max(0, slot), reserved, poolID, ws, we, now.UTC(), now.UTC(),
	); err != nil {
		return fmt.Errorf("upsert local active test quota reservation: %w", err)
	}
	return nil
}

func deleteTestQuotaReservationTx(ctx context.Context, tx *storeTx, testID string) error {
	testID = strings.TrimSpace(testID)
	if testID == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM test_quota_reservations WHERE test_id = ?`, testID); err != nil {
		return fmt.Errorf("delete test quota reservation for %q: %w", testID, err)
	}
	return nil
}

// lockSlotGuardSharedTx takes the shared lock on the singleton
// controller_slot_guard_state row on PostgreSQL: the lock every worker lease
// acquisition and renewal already takes through the scheduler_leases trigger
// (migration 115). A worker's term rotation, idle release and grant refusal
// take it instead of locking slot 0's lease row, so they never wait behind the
// primary's fenced writes (SO-09). It conflicts only with a non-slot-aware
// slot-0 write, which takes the guard row exclusively. A missing guard row
// (no primary has written slot 0 yet) is not an error.
func lockSlotGuardSharedTx(ctx context.Context, tx *storeTx, dialect storeDialect) error {
	if tx == nil || dialect != storeDialectPostgres {
		return nil
	}
	var slotAware any
	err := tx.QueryRowContext(ctx, `SELECT slot_aware FROM controller_slot_guard_state WHERE id = 1 FOR SHARE`).Scan(&slotAware)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}
