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

// ControllerScaleState holds the singleton durable autoscaling, draining, and
// retirement state managed by Primary (slot 0) in controller_scale_state.
type ControllerScaleState struct {
	DesiredSlots        int        `json:"desired_slots"`
	HeldDesiredReplicas int        `json:"held_desired_replicas"`
	DrainingSlots       []int      `json:"draining_slots"`
	ManualDrainSlots    []int      `json:"manual_drain_slots"`
	RetiredSlots        []int      `json:"retired_slots"`
	RetiringInstanceID  string     `json:"retiring_instance_id"`
	Revision            int64      `json:"revision"`
	LastScaleOutAt      *time.Time `json:"last_scale_out_at,omitempty"`
	LastScaleInAt       *time.Time `json:"last_scale_in_at,omitempty"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// WorkerSlotEmptiness summarizes remaining active work and lease ownership for
// a single worker execution slot (slot >= 1).
type WorkerSlotEmptiness struct {
	Slot              int  `json:"slot"`
	ActiveTests       int  `json:"active_tests"`
	PendingGrants     int  `json:"pending_grants"`
	QuotaReservations int  `json:"quota_reservations"`
	PendingArchives   int  `json:"pending_archives"`
	ActiveSessions    int  `json:"active_sessions"`
	FleetPools        int  `json:"fleet_pools"`
	ExecutionTargets  int  `json:"execution_targets"`
	ProvisioningReqs  int  `json:"provisioning_requests"`
	CapacityIntents   int  `json:"capacity_instance_intents"`
	OpenLiveTables    int  `json:"open_live_tables"`
	LiveLease         bool `json:"live_lease"`
}

// WorkEmpty reports whether the worker slot holds zero scheduled/active runs,
// pending grants, quota reservations, unresolved archives, live sessions,
// open live tables, or provisioning/capacity intents. Static fleet_pools and
// execution_targets bindings do not hold runtime work and do not block drain.
func (e WorkerSlotEmptiness) WorkEmpty() bool {
	return e.ActiveTests == 0 &&
		e.PendingGrants == 0 &&
		e.QuotaReservations == 0 &&
		e.PendingArchives == 0 &&
		e.ActiveSessions == 0 &&
		e.ProvisioningReqs == 0 &&
		e.CapacityIntents == 0 &&
		e.OpenLiveTables == 0
}

// DefaultControllerScaleState returns the idle singleton scale state.
func DefaultControllerScaleState() ControllerScaleState {
	return ControllerScaleState{
		DesiredSlots:     1,
		DrainingSlots:    []int{},
		ManualDrainSlots: []int{},
		RetiredSlots:     []int{},
	}
}

// IsActive reports whether any multi-controller scale-out state diverges from
// the single-slot idle baseline (desired_slots == 1, no drains, no retirements).
func (s ControllerScaleState) IsActive() bool {
	return s.DesiredSlots > 1 ||
		s.HeldDesiredReplicas > 0 ||
		len(s.DrainingSlots) > 0 ||
		len(s.ManualDrainSlots) > 0 ||
		len(s.RetiredSlots) > 0 ||
		strings.TrimSpace(s.RetiringInstanceID) != ""
}

func normalizeSlotList(slots []int) []int {
	if len(slots) == 0 {
		return []int{}
	}
	seen := make(map[int]struct{}, len(slots))
	out := make([]int, 0, len(slots))
	for _, slot := range slots {
		if slot < 1 {
			continue
		}
		if _, dup := seen[slot]; dup {
			continue
		}
		seen[slot] = struct{}{}
		out = append(out, slot)
	}
	slices.Sort(out)
	return out
}

func normalizeControllerScaleState(state ControllerScaleState) ControllerScaleState {
	if state.DesiredSlots < 1 {
		state.DesiredSlots = 1
	}
	if state.HeldDesiredReplicas < 0 {
		state.HeldDesiredReplicas = 0
	}
	if state.Revision < 0 {
		state.Revision = 0
	}
	state.DrainingSlots = normalizeSlotList(state.DrainingSlots)
	state.ManualDrainSlots = normalizeSlotList(state.ManualDrainSlots)
	state.RetiredSlots = normalizeSlotList(state.RetiredSlots)
	state.RetiringInstanceID = strings.TrimSpace(state.RetiringInstanceID)
	if state.LastScaleOutAt != nil {
		t := state.LastScaleOutAt.UTC()
		state.LastScaleOutAt = &t
	}
	if state.LastScaleInAt != nil {
		t := state.LastScaleInAt.UTC()
		state.LastScaleInAt = &t
	}
	if !state.UpdatedAt.IsZero() {
		state.UpdatedAt = state.UpdatedAt.UTC()
	}
	return state
}

func decodeSlotJSONList(raw string) ([]int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return []int{}, nil
	}
	var parsed []int
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return nil, err
	}
	return normalizeSlotList(parsed), nil
}

func encodeSlotJSONList(slots []int) (string, error) {
	normalized := normalizeSlotList(slots)
	raw, err := json.Marshal(normalized)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func scanControllerScaleState(row scanner) (ControllerScaleState, error) {
	var (
		state                             ControllerScaleState
		drainingJSON, manualJSON, retJSON string
		lastOut, lastIn, updatedAt        sql.NullTime
	)
	if err := row.Scan(
		&state.DesiredSlots,
		&state.HeldDesiredReplicas,
		&drainingJSON,
		&manualJSON,
		&retJSON,
		&state.RetiringInstanceID,
		&lastOut,
		&lastIn,
		&updatedAt,
		&state.Revision,
	); err != nil {
		return ControllerScaleState{}, err
	}
	var err error
	if state.DrainingSlots, err = decodeSlotJSONList(drainingJSON); err != nil {
		return ControllerScaleState{}, fmt.Errorf("decode draining_slots_json: %w", err)
	}
	if state.ManualDrainSlots, err = decodeSlotJSONList(manualJSON); err != nil {
		return ControllerScaleState{}, fmt.Errorf("decode manual_drain_slots_json: %w", err)
	}
	if state.RetiredSlots, err = decodeSlotJSONList(retJSON); err != nil {
		return ControllerScaleState{}, fmt.Errorf("decode retired_slots_json: %w", err)
	}
	if lastOut.Valid {
		t := lastOut.Time.UTC()
		state.LastScaleOutAt = &t
	}
	if lastIn.Valid {
		t := lastIn.Time.UTC()
		state.LastScaleInAt = &t
	}
	if updatedAt.Valid {
		state.UpdatedAt = updatedAt.Time.UTC()
	}
	return normalizeControllerScaleState(state), nil
}

// GetControllerScaleStateContext reads the singleton controller_scale_state row.
func (s *SQLiteStore) GetControllerScaleStateContext(ctx context.Context) (ControllerScaleState, error) {
	if s == nil || s.db == nil {
		return ControllerScaleState{}, errors.New("storage is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	state, err := scanControllerScaleState(s.db.QueryRowContext(ctx, `SELECT desired_slots, held_desired_replicas, draining_slots_json,
		manual_drain_slots_json, retired_slots_json, retiring_instance_id,
		last_scale_out_at, last_scale_in_at, updated_at, COALESCE(revision, 1)
		FROM controller_scale_state
		WHERE id = 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultControllerScaleState(), nil
	}
	if err != nil {
		return ControllerScaleState{}, fmt.Errorf("read controller scale state: %w", err)
	}
	return state, nil
}

// SaveControllerScaleStateIfPrimaryLeaseHeld persists the singleton
// controller_scale_state row only while the caller holds Primary (slot 0)
// execution leadership at the exact owner token and generation.
func (s *SQLiteStore) SaveControllerScaleStateIfPrimaryLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, state ControllerScaleState) (bool, ControllerScaleState, error) {
	held, _, saved, err := s.saveControllerScaleState(ctx, primaryOwnerID, primaryGeneration, nil, state)
	return held, saved, err
}

// CompareAndSaveControllerScaleStateIfPrimaryLeaseHeld atomically verifies
// expectedRevision on controller_scale_state under the Primary (slot 0) lease
// before persisting state and bumping revision (SO-50).
func (s *SQLiteStore) CompareAndSaveControllerScaleStateIfPrimaryLeaseHeld(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, expectedRevision int64, state ControllerScaleState) (bool, bool, ControllerScaleState, error) {
	return s.saveControllerScaleState(ctx, primaryOwnerID, primaryGeneration, &expectedRevision, state)
}

func (s *SQLiteStore) saveControllerScaleState(ctx context.Context, primaryOwnerID string, primaryGeneration uint64, expectedRevision *int64, state ControllerScaleState) (bool, bool, ControllerScaleState, error) {
	if s == nil || s.db == nil {
		return false, false, ControllerScaleState{}, errors.New("storage is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	state = normalizeControllerScaleState(state)
	drainingJSON, err := encodeSlotJSONList(state.DrainingSlots)
	if err != nil {
		return false, false, ControllerScaleState{}, fmt.Errorf("encode draining_slots_json: %w", err)
	}
	manualJSON, err := encodeSlotJSONList(state.ManualDrainSlots)
	if err != nil {
		return false, false, ControllerScaleState{}, fmt.Errorf("encode manual_drain_slots_json: %w", err)
	}
	retiredJSON, err := encodeSlotJSONList(state.RetiredSlots)
	if err != nil {
		return false, false, ControllerScaleState{}, fmt.Errorf("encode retired_slots_json: %w", err)
	}

	tx, err := s.beginExecutionLeaseTermTransactionContext(ctx, ExecutionLeaseName, primaryOwnerID, primaryGeneration)
	if err != nil || tx == nil {
		return false, false, ControllerScaleState{}, err
	}
	defer tx.Rollback()

	if expectedRevision != nil {
		selectQuery := `SELECT desired_slots, held_desired_replicas, draining_slots_json,
			manual_drain_slots_json, retired_slots_json, retiring_instance_id,
			last_scale_out_at, last_scale_in_at, updated_at, COALESCE(revision, 1)
			FROM controller_scale_state
			WHERE id = 1`
		if s.db.dialect == storeDialectPostgres {
			selectQuery += ` FOR UPDATE`
		}
		current, scanErr := scanControllerScaleState(tx.QueryRowContext(ctx, selectQuery))
		if errors.Is(scanErr, sql.ErrNoRows) {
			if *expectedRevision != 0 {
				return true, false, DefaultControllerScaleState(), nil
			}
		} else if scanErr != nil {
			return false, false, ControllerScaleState{}, fmt.Errorf("read current controller scale state: %w", scanErr)
		} else if current.Revision != *expectedRevision {
			return true, false, current, nil
		}
	}

	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return false, false, ControllerScaleState{}, fmt.Errorf("read database clock: %w", err)
	}
	state.UpdatedAt = now.UTC()

	var lastOutArg any
	if state.LastScaleOutAt != nil {
		lastOutArg = state.LastScaleOutAt.UTC()
	}
	var lastInArg any
	if state.LastScaleInAt != nil {
		lastInArg = state.LastScaleInAt.UTC()
	}

	if err := tx.QueryRowContext(ctx, `INSERT INTO controller_scale_state (
			id, desired_slots, held_desired_replicas, draining_slots_json,
			manual_drain_slots_json, retired_slots_json, retiring_instance_id,
			last_scale_out_at, last_scale_in_at, updated_at, revision
		) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT(id) DO UPDATE SET
			desired_slots = excluded.desired_slots,
			held_desired_replicas = excluded.held_desired_replicas,
			draining_slots_json = excluded.draining_slots_json,
			manual_drain_slots_json = excluded.manual_drain_slots_json,
			retired_slots_json = excluded.retired_slots_json,
			retiring_instance_id = excluded.retiring_instance_id,
			last_scale_out_at = excluded.last_scale_out_at,
			last_scale_in_at = excluded.last_scale_in_at,
			updated_at = excluded.updated_at,
			revision = controller_scale_state.revision + 1
		RETURNING revision`,
		state.DesiredSlots,
		state.HeldDesiredReplicas,
		drainingJSON,
		manualJSON,
		retiredJSON,
		state.RetiringInstanceID,
		lastOutArg,
		lastInArg,
		state.UpdatedAt,
	).Scan(&state.Revision); err != nil {
		return false, false, ControllerScaleState{}, fmt.Errorf("upsert controller scale state: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, false, ControllerScaleState{}, fmt.Errorf("commit controller scale state: %w", err)
	}
	return true, true, state, nil
}

// CheckWorkerSlotEmptinessContext inspects all shared durable tables for any
// work, lease, grant, quota reservation, archive work, live session, pool/target
// binding, or capacity intent owned by worker slot >= 1.
func (s *SQLiteStore) CheckWorkerSlotEmptinessContext(ctx context.Context, slot int) (WorkerSlotEmptiness, error) {
	if s == nil || s.db == nil {
		return WorkerSlotEmptiness{}, errors.New("storage is not initialized")
	}
	if slot < 1 {
		return WorkerSlotEmptiness{}, fmt.Errorf("worker slot must be >= 1, got %d", slot)
	}
	leaseName, err := ExecutionLeaseNameForSlot(slot)
	if err != nil {
		return WorkerSlotEmptiness{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return WorkerSlotEmptiness{}, err
	}
	defer tx.Rollback()

	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return WorkerSlotEmptiness{}, fmt.Errorf("read database clock: %w", err)
	}

	result := WorkerSlotEmptiness{Slot: slot}
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM scheduler_leases WHERE name = ? AND expires_at > ?
	)`, leaseName, now).Scan(&result.LiveLease); err != nil {
		return WorkerSlotEmptiness{}, fmt.Errorf("check worker slot %d lease: %w", slot, err)
	}

	terminalIn := sqlLiteralIn(runcontract.TerminalRunStatuses)
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tests
		WHERE execution_slot = ?
		  AND (placement_state = 'in_window' OR status IS NULL OR status NOT IN `+terminalIn+`)`,
		slot).Scan(&result.ActiveTests); err != nil {
		return WorkerSlotEmptiness{}, fmt.Errorf("count worker slot %d active tests: %w", slot, err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tests
		WHERE grant_slot = ? AND placement_state = 'granted'`,
		slot).Scan(&result.PendingGrants); err != nil {
		return WorkerSlotEmptiness{}, fmt.Errorf("count worker slot %d pending grants: %w", slot, err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM test_quota_reservations
		WHERE execution_slot = ?`, slot).Scan(&result.QuotaReservations); err != nil {
		return WorkerSlotEmptiness{}, fmt.Errorf("count worker slot %d quota reservations: %w", slot, err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tests t
		WHERE t.execution_slot = ?
		  AND (
			EXISTS (SELECT 1 FROM archive_finalization_jobs j WHERE j.test_id = t.id AND COALESCE(j.refresh_token, '') = '')
			OR EXISTS (
				SELECT 1 FROM run_archive_collection_intents c
				WHERE c.test_id = t.id
				  AND c.project_id = t.project_id
				  AND c.test_start_time = t.start_time
				  AND c.resolved = 0
				  AND c.exhausted = 0
			)
		  )`, slot).Scan(&result.PendingArchives); err != nil {
		return WorkerSlotEmptiness{}, fmt.Errorf("count worker slot %d pending archives: %w", slot, err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM replay_session_leases
		WHERE execution_slot = ? AND state = 'active' AND expires_at > ?`,
		slot, now).Scan(&result.ActiveSessions); err != nil {
		return WorkerSlotEmptiness{}, fmt.Errorf("count worker slot %d active sessions: %w", slot, err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM fleet_pools WHERE execution_slot = ?`, slot).
		Scan(&result.FleetPools); err != nil {
		return WorkerSlotEmptiness{}, fmt.Errorf("count worker slot %d fleet pools: %w", slot, err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM execution_targets WHERE execution_slot = ?`, slot).
		Scan(&result.ExecutionTargets); err != nil {
		return WorkerSlotEmptiness{}, fmt.Errorf("count worker slot %d execution targets: %w", slot, err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM provisioning_requests WHERE execution_slot = ? AND LOWER(TRIM(COALESCE(status, ''))) NOT IN `+sqlLiteralIn(provisioningRequestFinishedStatuses), slot).
		Scan(&result.ProvisioningReqs); err != nil {
		return WorkerSlotEmptiness{}, fmt.Errorf("count worker slot %d provisioning requests: %w", slot, err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM capacity_instance_intents
		WHERE execution_slot = ? AND state <> ?`, slot, CapacityIntentTerminated).
		Scan(&result.CapacityIntents); err != nil {
		return WorkerSlotEmptiness{}, fmt.Errorf("count worker slot %d capacity intents: %w", slot, err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM live_tables
		WHERE owner_lease_name = ? AND state <> 'closed'`, leaseName).
		Scan(&result.OpenLiveTables); err != nil {
		return WorkerSlotEmptiness{}, fmt.Errorf("count worker slot %d open live tables: %w", slot, err)
	}
	return result, nil
}

// HighestActiveWorkerSlotContext returns the highest worker slot (>= 1) that
// still owns non-empty durable state across active/orphaned runs, grants, quota
// reservations, provisioning, capacity intents, replay sessions, or live tables.
func (s *SQLiteStore) HighestActiveWorkerSlotContext(ctx context.Context) (int, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("storage is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return 0, fmt.Errorf("read database clock: %w", err)
	}
	terminalIn := sqlLiteralIn(runcontract.TerminalRunStatuses)
	maxSlot := 0
	scanMax := func(q string, args ...any) error {
		var slot sql.NullInt64
		if err := tx.QueryRowContext(ctx, q, args...).Scan(&slot); err != nil {
			return err
		}
		if slot.Valid && int(slot.Int64) > maxSlot {
			maxSlot = int(slot.Int64)
		}
		return nil
	}
	if err := scanMax(`SELECT MAX(execution_slot) FROM tests WHERE execution_slot >= 1 AND (placement_state = 'in_window' OR status IS NULL OR status NOT IN ` + terminalIn + `)`); err != nil {
		return 0, err
	}
	if err := scanMax(`SELECT MAX(grant_slot) FROM tests WHERE grant_slot >= 1 AND placement_state = 'granted'`); err != nil {
		return 0, err
	}
	if err := scanMax(`SELECT MAX(t.execution_slot) FROM tests t
		WHERE t.execution_slot >= 1
		  AND (
			EXISTS (SELECT 1 FROM archive_finalization_jobs j WHERE j.test_id = t.id AND COALESCE(j.refresh_token, '') = '')
			OR EXISTS (
				SELECT 1 FROM run_archive_collection_intents c
				WHERE c.test_id = t.id
				  AND c.project_id = t.project_id
				  AND c.test_start_time = t.start_time
				  AND c.resolved = 0
				  AND c.exhausted = 0
			)
		  )`); err != nil {
		return 0, err
	}
	if err := scanMax(`SELECT MAX(execution_slot) FROM test_quota_reservations WHERE execution_slot >= 1`); err != nil {
		return 0, err
	}
	if err := scanMax(`SELECT MAX(execution_slot) FROM provisioning_requests WHERE execution_slot >= 1 AND LOWER(TRIM(COALESCE(status, ''))) NOT IN ` + sqlLiteralIn(provisioningRequestFinishedStatuses)); err != nil {
		return 0, err
	}
	if err := scanMax(`SELECT MAX(execution_slot) FROM capacity_instance_intents WHERE execution_slot >= 1 AND state <> ?`, CapacityIntentTerminated); err != nil {
		return 0, err
	}
	if err := scanMax(`SELECT MAX(execution_slot) FROM replay_session_leases WHERE execution_slot >= 1 AND state = 'active' AND expires_at > ?`, now); err != nil {
		return 0, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT owner_lease_name FROM live_tables WHERE state <> 'closed' AND owner_lease_name LIKE ?`, WorkerExecutionLeasePrefix+"%")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var leaseName string
		if scanErr := rows.Scan(&leaseName); scanErr != nil {
			return 0, scanErr
		}
		if slot, ok := ExecutionSlotForLeaseName(leaseName); ok && slot > maxSlot {
			maxSlot = slot
		}
	}
	return maxSlot, rows.Err()
}
