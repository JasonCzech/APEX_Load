package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const controllerInstancePruneBatch = 64

// ControllerInstanceRecord persists a live controller process's identity,
// build metadata, optional slot assignment, state, and load components.
type ControllerInstanceRecord struct {
	ID                string             `json:"id"`
	ProcessNonce      string             `json:"-"`
	InternalAddr      string             `json:"internal_addr"`
	BuildVersion      string             `json:"build_version"`
	BuildCommit       string             `json:"build_commit"`
	ExecutionSlot     *int               `json:"execution_slot"`
	State             string             `json:"state"`
	WrappingKeyStatus string             `json:"wrapping_key_status"`
	LoadScoreMilli    int64              `json:"load_score_milli"`
	LoadComponents    map[string]float64 `json:"load_components,omitempty"`
	StartedAt         time.Time          `json:"started_at"`
	HeartbeatAt       time.Time          `json:"heartbeat_at"`
	ExpiresAt         time.Time          `json:"expires_at"`
	UpdatedAt         time.Time          `json:"updated_at"`
}

// ErrDuplicateControllerInstanceID indicates two distinct live controller pods
// (different process nonce and internal address) attempted to register with
// the same controller ID before the existing heartbeat expired.
var ErrDuplicateControllerInstanceID = errors.New("duplicate live controller instance ID")

// UpsertControllerInstanceContext records or refreshes a live controller
// instance row using the database clock for heartbeat and expiration times, and
// removes a bounded batch of expired rows.
func (s *SQLiteStore) UpsertControllerInstanceContext(ctx context.Context, record ControllerInstanceRecord, ttl time.Duration) (ControllerInstanceRecord, error) {
	if s == nil || s.db == nil {
		return ControllerInstanceRecord{}, errors.New("controller instance store is not initialized")
	}
	record.ID = strings.TrimSpace(record.ID)
	record.ProcessNonce = strings.TrimSpace(record.ProcessNonce)
	if record.ID == "" || record.ProcessNonce == "" {
		return ControllerInstanceRecord{}, errors.New("controller instance id and process nonce are required")
	}
	if ttl <= 0 {
		return ControllerInstanceRecord{}, errors.New("controller instance ttl must be positive")
	}
	record.InternalAddr = strings.TrimSpace(record.InternalAddr)
	record.BuildVersion = strings.TrimSpace(record.BuildVersion)
	record.BuildCommit = strings.TrimSpace(record.BuildCommit)
	record.State = strings.TrimSpace(record.State)
	if record.State == "" {
		record.State = "standby"
	}
	record.WrappingKeyStatus = strings.TrimSpace(record.WrappingKeyStatus)
	if record.WrappingKeyStatus == "" {
		record.WrappingKeyStatus = "unconfigured"
	}
	if record.LoadScoreMilli < 0 {
		record.LoadScoreMilli = 0
	}
	if record.LoadScoreMilli > 1000 {
		record.LoadScoreMilli = 1000
	}
	componentsJSON := "{}"
	if len(record.LoadComponents) > 0 {
		encoded, err := json.Marshal(record.LoadComponents)
		if err != nil {
			return ControllerInstanceRecord{}, fmt.Errorf("encode load components: %w", err)
		}
		componentsJSON = string(encoded)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ControllerInstanceRecord{}, err
	}
	defer tx.Rollback()

	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return ControllerInstanceRecord{}, fmt.Errorf("read controller instance database clock: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM controller_instances
		WHERE id IN (
			SELECT id FROM controller_instances
			WHERE expires_at <= ?
			ORDER BY expires_at, id
			LIMIT ?
		)`, now, controllerInstancePruneBatch); err != nil {
		return ControllerInstanceRecord{}, fmt.Errorf("prune expired controller instances: %w", err)
	}

	var existingNonce, existingAddr string
	var existingStarted, existingExpires time.Time
	err = tx.QueryRowContext(ctx, `SELECT process_nonce, internal_addr, started_at, expires_at FROM controller_instances WHERE id = ?`, record.ID).
		Scan(&existingNonce, &existingAddr, &existingStarted, &existingExpires)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ControllerInstanceRecord{}, fmt.Errorf("read existing controller instance: %w", err)
	}
	if err == nil && existingExpires.After(now) && existingNonce != "" && existingNonce != record.ProcessNonce && existingAddr != "" && record.InternalAddr != "" && existingAddr != record.InternalAddr {
		return ControllerInstanceRecord{}, fmt.Errorf("%w: id=%q already active at %s until %s", ErrDuplicateControllerInstanceID, record.ID, existingAddr, existingExpires.UTC().Format(time.RFC3339))
	}
	startedAt := now
	if err == nil && existingNonce == record.ProcessNonce && !existingStarted.IsZero() {
		startedAt = existingStarted.UTC()
	}

	expiresAt := now.Add(ttl)
	var executionSlot any
	if record.ExecutionSlot != nil {
		executionSlot = int64(*record.ExecutionSlot)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO controller_instances (
		id, process_nonce, internal_addr, build_version, build_commit,
		execution_slot, state, wrapping_key_status, load_score_milli, load_components_json,
		started_at, heartbeat_at, expires_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET
		process_nonce = excluded.process_nonce,
		internal_addr = excluded.internal_addr,
		build_version = excluded.build_version,
		build_commit = excluded.build_commit,
		execution_slot = excluded.execution_slot,
		state = excluded.state,
		wrapping_key_status = excluded.wrapping_key_status,
		load_score_milli = excluded.load_score_milli,
		load_components_json = excluded.load_components_json,
		started_at = CASE WHEN controller_instances.process_nonce = excluded.process_nonce THEN controller_instances.started_at ELSE excluded.started_at END,
		heartbeat_at = excluded.heartbeat_at,
		expires_at = excluded.expires_at,
		updated_at = excluded.updated_at`,
		record.ID, record.ProcessNonce, record.InternalAddr, record.BuildVersion, record.BuildCommit,
		executionSlot, record.State, record.WrappingKeyStatus, record.LoadScoreMilli, componentsJSON,
		startedAt, now, expiresAt, now); err != nil {
		return ControllerInstanceRecord{}, fmt.Errorf("upsert controller instance: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return ControllerInstanceRecord{}, fmt.Errorf("commit controller instance: %w", err)
	}

	out := record
	out.LoadComponents = cloneLoadComponentsMap(record.LoadComponents)
	out.StartedAt = startedAt
	out.HeartbeatAt = now
	out.ExpiresAt = expiresAt
	out.UpdatedAt = now
	return out, nil
}

// ListLiveControllerInstancesContext lists all non-expired controller
// instances judged by the database clock.
func (s *SQLiteStore) ListLiveControllerInstancesContext(ctx context.Context) ([]ControllerInstanceRecord, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("controller instance store is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var opts *sql.TxOptions
	if s.db.dialect == storeDialectPostgres {
		opts = &sql.TxOptions{ReadOnly: true}
	}
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	now, err := preciseDatabaseTimeContext(ctx, tx, s.db.dialect)
	if err != nil {
		return nil, fmt.Errorf("read controller instance database clock: %w", err)
	}

	rows, err := tx.QueryContext(ctx, `SELECT
		id, process_nonce, internal_addr, build_version, build_commit,
		execution_slot, state, wrapping_key_status, load_score_milli, load_components_json,
		started_at, heartbeat_at, expires_at, updated_at
		FROM controller_instances
		WHERE expires_at > ?
		ORDER BY CASE WHEN execution_slot IS NULL THEN 1 ELSE 0 END, execution_slot ASC, started_at ASC, id ASC`, now)
	if err != nil {
		return nil, fmt.Errorf("list live controller instances: %w", err)
	}
	defer rows.Close()

	out := make([]ControllerInstanceRecord, 0, 8)
	for rows.Next() {
		var rec ControllerInstanceRecord
		var slot sql.NullInt64
		var componentsRaw string
		if err := rows.Scan(
			&rec.ID, &rec.ProcessNonce, &rec.InternalAddr, &rec.BuildVersion, &rec.BuildCommit,
			&slot, &rec.State, &rec.WrappingKeyStatus, &rec.LoadScoreMilli, &componentsRaw,
			&rec.StartedAt, &rec.HeartbeatAt, &rec.ExpiresAt, &rec.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan controller instance: %w", err)
		}
		if slot.Valid {
			v := int(slot.Int64)
			rec.ExecutionSlot = &v
		}
		rec.StartedAt = rec.StartedAt.UTC()
		rec.HeartbeatAt = rec.HeartbeatAt.UTC()
		rec.ExpiresAt = rec.ExpiresAt.UTC()
		rec.UpdatedAt = rec.UpdatedAt.UTC()
		if strings.TrimSpace(componentsRaw) != "" {
			var parsed map[string]float64
			if err := json.Unmarshal([]byte(componentsRaw), &parsed); err == nil {
				rec.LoadComponents = parsed
			}
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteControllerInstanceContext removes a controller instance row only when
// both its id and process_nonce match the caller's running process.
func (s *SQLiteStore) DeleteControllerInstanceContext(ctx context.Context, id, processNonce string) error {
	if s == nil || s.db == nil {
		return nil
	}
	id = strings.TrimSpace(id)
	processNonce = strings.TrimSpace(processNonce)
	if id == "" || processNonce == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM controller_instances WHERE id = ? AND process_nonce = ?`, id, processNonce)
	return err
}

func cloneLoadComponentsMap(in map[string]float64) map[string]float64 {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]float64, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
